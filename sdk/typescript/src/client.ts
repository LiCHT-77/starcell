import http from "node:http";

// Uint8Array, not Buffer: the published types stay usable without @types/node.
const encode = (text: string): Uint8Array => new TextEncoder().encode(text);
const decode = (bytes: Uint8Array): string => new TextDecoder().decode(bytes);

export type Limits = {
  memoryBytes?: number;
  cpuShares?: number;
  cpuPercent?: number;
  maxPids?: number;
};

export type EnvironmentRecord = {
  id: string;
  image: string;
  parent?: string;
  lower: string[];
  limits: Limits;
  createdAt: string;
};

export type SnapshotRecord = {
  id: string;
  environmentId: string;
  image: string;
  lower: string[];
  diff: string;
  createdAt: string;
};

export type ExecRequest = {
  argv: string[];
  cwd?: string;
  env?: Record<string, string>;
  stdin?: string;
  timeoutMs?: number;
};

export type ExecResult = {
  exitCode: number;
  stdout: string;
  stderr: string;
  truncated: boolean;
};

export type DirEntry = {
  name: string;
  dir: boolean;
  size: number;
  mode: string;
  mtime: string;
};

export type Isolation = {
  namespaces: string[];
  network: string;
  seccomp: string;
  userNamespace: boolean;
};

export type RuntimeInfo = {
  layerfs: string;
  runner: string;
  isolation: Isolation;
  images: string[];
};

export class StarcellError extends Error {
  code: string;
  status: number;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "StarcellError";
    this.status = status;
    this.code = code;
  }
}

type RawResponse = { status: number; body: Uint8Array };

function send(
  socketPath: string,
  method: string,
  path: string,
  body?: Uint8Array,
): Promise<RawResponse> {
  return new Promise((resolve, reject) => {
    const req = http.request(
      { socketPath, method, path, headers: body ? { "content-length": body.length } : {} },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () =>
          resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks) }),
        );
      },
    );
    req.on("error", reject);
    if (body) req.write(body);
    req.end();
  });
}

export class StarcellClient {
  readonly socketPath: string;

  constructor(options: { socketPath: string }) {
    this.socketPath = options.socketPath;
  }

  async raw(method: string, path: string, body?: Uint8Array): Promise<Uint8Array> {
    const res = await send(this.socketPath, method, path, body);
    if (res.status >= 400) {
      let code = "unknown";
      let message = decode(res.body);
      try {
        const parsed = JSON.parse(message) as { error?: { code: string; message: string } };
        if (parsed.error) {
          code = parsed.error.code;
          message = parsed.error.message;
        }
      } catch {}
      throw new StarcellError(res.status, code, message);
    }
    return res.body;
  }

  async json<T>(method: string, path: string, body?: unknown): Promise<T> {
    const payload = body === undefined ? undefined : encode(JSON.stringify(body));
    const out = await this.raw(method, path, payload);
    return out.length === 0 ? (undefined as T) : (JSON.parse(decode(out)) as T);
  }

  info(): Promise<RuntimeInfo> {
    return this.json("GET", "/v1/info");
  }

  async create(options: { image: string; limits?: Limits }): Promise<Environment> {
    const record = await this.json<EnvironmentRecord>("POST", "/v1/environments", {
      image: options.image,
      limits: options.limits ?? {},
    });
    return new Environment(this, record);
  }

  async get(id: string): Promise<Environment> {
    const record = await this.json<EnvironmentRecord>(
      "GET",
      `/v1/environments/${encodeURIComponent(id)}`,
    );
    return new Environment(this, record);
  }

  async list(): Promise<Environment[]> {
    const out = await this.json<{ environments: EnvironmentRecord[] }>("GET", "/v1/environments");
    return out.environments.map((record) => new Environment(this, record));
  }

  snapshots(): Promise<{ snapshots: SnapshotRecord[] }> {
    return this.json("GET", "/v1/snapshots");
  }

  async deleteSnapshot(snapshotId: string): Promise<void> {
    await this.raw("DELETE", `/v1/snapshots/${encodeURIComponent(snapshotId)}`);
  }

  async restore(snapshotId: string, limits?: Limits): Promise<Environment> {
    const record = await this.json<EnvironmentRecord>(
      "POST",
      `/v1/snapshots/${encodeURIComponent(snapshotId)}/clone`,
      { limits: limits ?? {} },
    );
    return new Environment(this, record);
  }
}

export class Environment {
  readonly client: StarcellClient;
  readonly record: EnvironmentRecord;

  constructor(client: StarcellClient, record: EnvironmentRecord) {
    this.client = client;
    this.record = record;
  }

  get id(): string {
    return this.record.id;
  }

  private get base(): string {
    return `/v1/environments/${encodeURIComponent(this.record.id)}`;
  }

  exec(
    command: string | ExecRequest,
    options?: { cwd?: string; timeoutMs?: number },
  ): Promise<ExecResult> {
    const request: ExecRequest =
      typeof command === "string"
        ? { argv: ["/bin/sh", "-c", command], cwd: options?.cwd, timeoutMs: options?.timeoutMs }
        : command;
    return this.client.json("POST", `${this.base}/exec`, request);
  }

  readonly files = {
    read: async (path: string): Promise<string> => {
      return decode(await this.client.raw("GET", this.filesURL(path)));
    },
    write: async (path: string, data: string): Promise<void> => {
      await this.client.raw("PUT", this.filesURL(path), encode(data));
    },
    remove: async (path: string): Promise<void> => {
      await this.client.raw("DELETE", this.filesURL(path));
    },
    list: async (path: string): Promise<DirEntry[]> => {
      const out = await this.client.json<{ entries: DirEntry[] }>(
        "GET",
        `${this.base}/files/list?path=${encodeURIComponent(path)}`,
      );
      return out.entries;
    },
  };

  snapshot(): Promise<SnapshotRecord> {
    return this.client.json("POST", `${this.base}/snapshots`);
  }

  async fork(): Promise<Environment> {
    const snapshot = await this.snapshot();
    return this.client.restore(snapshot.id, this.record.limits);
  }

  async destroy(): Promise<void> {
    await this.client.raw("DELETE", this.base);
  }

  private filesURL(path: string): string {
    return `${this.base}/files?path=${encodeURIComponent(path)}`;
  }
}
