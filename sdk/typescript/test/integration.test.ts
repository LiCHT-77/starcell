import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";

import { StarcellClient, StarcellError, createEnvironmentTools } from "../src/index.ts";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const stateRoot = fs.mkdtempSync(
  path.join(process.env.STARCELL_TEST_ROOT ?? os.tmpdir(), "starcell-it-"),
);
const socketPath = path.join(stateRoot, "starcelld.sock");
const client = new StarcellClient({ socketPath });

// The image is a busybox rootfs: the environment runs its own /bin/sh, not the host's.
function writeBusyboxImage(image: string): void {
  for (const dir of ["bin", "proc", "dev", "sys", "tmp", "root", "workspace"]) {
    fs.mkdirSync(path.join(image, dir), { recursive: true });
  }
  fs.copyFileSync("/bin/busybox", path.join(image, "bin", "busybox"));
  fs.chmodSync(path.join(image, "bin", "busybox"), 0o755);
  for (const applet of [
    "sh", "echo", "cat", "ls", "pwd", "hostname", "sleep", "id", "ln", "rm", "dd",
    "mkfifo", "mknod",
  ]) {
    fs.symlinkSync("busybox", path.join(image, "bin", applet));
  }
  fs.writeFileSync(path.join(image, "workspace", "README"), "from image\n");
}

let daemon: ReturnType<typeof spawn>;

before(async () => {
  writeBusyboxImage(path.join(stateRoot, "images", "base"));

  const binary = path.join(stateRoot, "starcelld");
  const build = spawnSync("go", ["build", "-o", binary, "./cmd/starcelld"], {
    cwd: repoRoot,
    encoding: "utf8",
  });
  assert.equal(build.status, 0, build.stderr);

  daemon = spawn(binary, ["-root", stateRoot, "-socket", socketPath], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  const deadline = Date.now() + 10_000;
  while (!fs.existsSync(socketPath)) {
    if (Date.now() > deadline || daemon.exitCode !== null) {
      throw new Error("starcelld did not start");
    }
    await new Promise((r) => setTimeout(r, 25));
  }
});

after(() => {
  daemon?.kill("SIGTERM");
  fs.rmSync(stateRoot, { recursive: true, force: true });
  fs.rmSync(socketPath, { force: true });
});

test("info reports the active backends and what they enforce", async () => {
  assert.deepEqual(await client.info(), {
    layerfs: "overlay",
    runner: "crun",
    isolation: {
      namespaces: ["pid", "ipc", "uts", "mount", "cgroup", "network"],
      network: "nat",
      seccomp: "denylist",
      userNamespace: false,
    },
    images: ["base"],
  });
});

test("commands run isolated inside the environment", async () => {
  const env = await client.create({ image: "base", limits: { memoryBytes: 1 << 30, maxPids: 128 } });

  const where = await env.exec("pwd && echo $$ && hostname", { cwd: "/workspace" });
  assert.equal(where.exitCode, 0);
  assert.deepEqual(where.stdout.split("\n"), ["/workspace", "1", env.id, ""]);
  await env.destroy();
});

test("the pid limit stops a runaway environment", async () => {
  const command = "echo $(echo nested)";
  const limited = await client.create({ image: "base", limits: { maxPids: 1 } });
  const roomy = await client.create({ image: "base", limits: { maxPids: 128 } });

  assert.deepEqual(await roomy.exec(command), {
    exitCode: 0,
    stdout: "nested\n",
    stderr: "",
    truncated: false,
  });
  const blocked = await limited.exec(command);
  assert.notEqual(blocked.exitCode, 0);
  assert.match(blocked.stderr, /can't fork|Resource temporarily unavailable/);

  await limited.destroy();
  await roomy.destroy();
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
    await byName.get("bash")!.execute({ command: "sh /workspace/main.sh" }),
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
  await parent.exec("echo installed > /workspace/tool.txt");

  const fork = await parent.fork();
  assert.equal(await fork.files.read("/workspace/tool.txt"), "installed\n");
  assert.notEqual(fork.id, parent.id);

  await fork.files.write("/workspace/fork-only.txt", "x");
  await assert.rejects(parent.files.read("/workspace/fork-only.txt"), StarcellError);

  const ids = (await client.list()).map((e) => e.id);
  assert.ok(ids.includes(parent.id) && ids.includes(fork.id));
  await fork.destroy();
  await parent.destroy();
});

test("a symlink made inside the environment does not reach the host", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  const marker = path.join(stateRoot, "host-secret");
  fs.writeFileSync(marker, "host\n");

  await env.exec(`ln -s ${marker} /workspace/link && ln -s / /workspace/root`);
  await assert.rejects(env.files.read("/workspace/link"), StarcellError);
  await env.files.remove("/workspace/link");
  assert.equal(fs.readFileSync(marker, "utf8"), "host\n");

  const listed = (await env.files.list("/workspace/root")).map((e) => e.name);
  assert.ok(listed.includes("workspace"), `a link to / left the environment: ${listed}`);
  await env.destroy();
});

test("a file past the cap is refused instead of loaded into the runtime", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  const made = await env.exec("dd if=/dev/zero of=/workspace/big bs=1M seek=65 count=0");
  assert.equal(made.exitCode, 0, made.stderr);

  const error = await env.files.read("/workspace/big").then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(error?.code, "too_large");
  assert.equal(error?.status, 413);

  const rejected = await env.files.write("/workspace/written", "x".repeat((64 << 20) + 1)).then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(rejected?.code, "too_large");
  await env.destroy();
});

test("a special file where a file is expected does not block the runtime", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  assert.equal((await env.exec("mkfifo /workspace/pipe")).exitCode, 0);

  const error = await env.files.read("/workspace/pipe").then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(error?.code, "invalid_argument");
  assert.equal((await env.exec("echo still alive")).stdout, "still alive\n");
  await env.destroy();
});

test("a file deleted before the snapshot stays deleted in the fork", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  await env.exec("rm /workspace/README");
  const fork = await env.fork();
  await assert.rejects(fork.files.read("/workspace/README"), StarcellError);
  assert.equal((await fork.exec("ls /workspace")).stdout, "");
  await fork.destroy();
  await env.destroy();
});

test("an exec that outlives its timeout is reported as one", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  const started = Date.now();
  const error = await env.exec({ argv: ["/bin/sleep", "30"], timeoutMs: 300 }).then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(error?.code, "timeout");
  assert.ok(Date.now() - started < 15_000, "the command outlived its timeout");
  await env.destroy();
});

test("a runaway command does not keep its environment alive", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  const running = env.exec({ argv: ["/bin/sleep", "600"], timeoutMs: 600_000 }).then(
    () => null,
    (e: StarcellError) => e,
  );
  await new Promise((r) => setTimeout(r, 300));

  const started = Date.now();
  await env.destroy();
  assert.ok(Date.now() - started < 15_000, "destroy waited for the command");
  assert.ok((await running) instanceof StarcellError, "the command was not stopped");
  assert.ok(!(await client.list()).some((e) => e.id === env.id));
});

test("an environment created without limits still gets the daemon's", async () => {
  const env = await client.create({ image: "base" });
  assert.deepEqual(env.record.limits, {
    memoryBytes: 2 * 1024 ** 3,
    cpuShares: 1024,
    cpuPercent: 200,
    maxPids: 512,
  });
  const quota = await env.exec(
    "cat /sys/fs/cgroup/cpu.max 2>/dev/null || cat /sys/fs/cgroup/cpu/cpu.cfs_quota_us",
  );
  assert.match(quota.stdout, /^200000/, `the absolute CPU cap did not reach the cgroup: ${quota.stderr}`);
  await env.destroy();
});

test("a snapshot is deletable once nothing clones it", async () => {
  const env = await client.create({ image: "base", limits: { maxPids: 64 } });
  const snapshot = await env.snapshot();
  const clone = await client.restore(snapshot.id);
  const inUse = await client.deleteSnapshot(snapshot.id).then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(inUse?.code, "in_use");

  await clone.destroy();
  await client.deleteSnapshot(snapshot.id);
  const left = (await client.snapshots()).snapshots.map((s) => s.id);
  assert.ok(!left.includes(snapshot.id), `the snapshot survived: ${left}`);
  await env.destroy();
});

test("paths outside the environment are rejected", async () => {
  const env = await client.create({ image: "base" });
  const error = await client.get("../../etc").then(
    () => null,
    (e: StarcellError) => e,
  );
  assert.equal(error?.code, "invalid_argument");
  await assert.rejects(env.files.read("/../../../etc/hosts"), (e: StarcellError) => {
    assert.equal(e.code, "not_found");
    return true;
  });
  await env.destroy();
});
