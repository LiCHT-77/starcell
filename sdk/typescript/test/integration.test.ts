import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";

import { AsterismClient, AsterismError, createEnvironmentTools } from "../src/index.ts";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const stateRoot = fs.mkdtempSync(path.join(os.tmpdir(), "asterism-it-"));
const socketPath = path.join(os.tmpdir(), `asterism-${process.pid}.sock`);
const client = new AsterismClient({ socketPath });

let daemon: ReturnType<typeof spawn>;

before(async () => {
  fs.mkdirSync(path.join(stateRoot, "images", "base", "workspace"), { recursive: true });
  fs.writeFileSync(path.join(stateRoot, "images", "base", "workspace", "README"), "from image\n");

  const binary = path.join(stateRoot, "asterismd");
  const build = spawnSync("go", ["build", "-o", binary, "./cmd/asterismd"], {
    cwd: repoRoot,
    encoding: "utf8",
  });
  assert.equal(build.status, 0, build.stderr);

  daemon = spawn(
    binary,
    ["-root", stateRoot, "-socket", socketPath, "-layerfs", "copy", "-runner", "exec"],
    { stdio: ["ignore", "pipe", "pipe"] },
  );
  const deadline = Date.now() + 10_000;
  while (!fs.existsSync(socketPath)) {
    if (Date.now() > deadline || daemon.exitCode !== null) {
      throw new Error("asterismd did not start");
    }
    await new Promise((r) => setTimeout(r, 25));
  }
});

after(() => {
  daemon?.kill("SIGTERM");
  fs.rmSync(stateRoot, { recursive: true, force: true });
  fs.rmSync(socketPath, { force: true });
});

test("info reports the active backends", async () => {
  assert.deepEqual(await client.info(), {
    layerfs: "copy",
    runner: "exec",
    isolated: false,
    images: ["base"],
  });
});

test("an environment is seeded from its image and runs commands", async () => {
  const env = await client.create({ image: "base", limits: { memoryBytes: 1 << 30, maxPids: 128 } });
  assert.equal(await env.files.read("/workspace/README"), "from image\n");

  const result = await env.exec("echo hello && echo oops >&2", { cwd: "/workspace" });
  assert.equal(result.exitCode, 0);
  assert.equal(result.stdout, "hello\n");
  assert.equal(result.stderr, "oops\n");

  await env.files.write("/workspace/app.ts", "const port = 3000;\n");
  assert.deepEqual(
    (await env.files.list("/workspace")).map((e) => e.name).sort(),
    ["README", "app.ts"],
  );
  await env.destroy();
});

test("agent tools execute against the environment", async () => {
  const env = await client.create({ image: "base" });
  const tools = createEnvironmentTools(env);
  const byName = new Map(tools.map((t) => [t.name, t]));

  assert.equal(
    await byName.get("write")!.execute({ path: "/workspace/main.sh", content: "echo v1\n" }),
    "wrote /workspace/main.sh",
  );
  await byName.get("edit")!.execute({
    path: "/workspace/main.sh",
    oldText: "v1",
    newText: "v2",
  });
  assert.equal(await byName.get("read")!.execute({ path: "/workspace/main.sh" }), "echo v2\n");
  assert.equal(
    await byName.get("bash")!.execute({ command: "sh main.sh", cwd: "/workspace" }),
    "v2\n",
  );
  assert.match(await byName.get("bash")!.execute({ command: "exit 3" }), /^exit 3/);
  await assert.rejects(
    byName.get("read")!.execute({ path: "/workspace/missing" }),
    /not found/,
  );
  await env.destroy();
});

test("a fork keeps the snapshot state and diverges from its parent", async () => {
  const parent = await client.create({ image: "base" });
  await parent.exec("echo installed > tool.txt", { cwd: "/workspace" });

  const fork = await parent.fork();
  assert.equal(await fork.files.read("/workspace/tool.txt"), "installed\n");
  assert.notEqual(fork.id, parent.id);

  await fork.files.write("/workspace/fork-only.txt", "x");
  await assert.rejects(parent.files.read("/workspace/fork-only.txt"), AsterismError);

  const ids = (await client.list()).map((e) => e.id);
  assert.ok(ids.includes(parent.id) && ids.includes(fork.id));
  await fork.destroy();
  await parent.destroy();
});

test("paths outside the environment are rejected", async () => {
  const env = await client.create({ image: "base" });
  const error = await client.get("../../etc").then(
    () => null,
    (e: AsterismError) => e,
  );
  assert.equal(error?.code, "invalid_argument");
  await assert.rejects(env.files.read("/../../../etc/hosts"), (e: AsterismError) => {
    assert.equal(e.code, "not_found");
    return true;
  });
  await env.destroy();
});
