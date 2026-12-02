# @starcell/environment

Client for the [starcell](https://github.com/LiCHT-77/starcell) environment runtime. The harness runs here; commands run in the environment, reached over the `starcelld` unix socket.

```sh
npm install @starcell/environment
```

```ts
import { StarcellClient, createEnvironmentTools } from "@starcell/environment";

const client = new StarcellClient({ socketPath: "/run/starcell/starcelld.sock" });
const env = await client.create({ image: "ubuntu-dev" });

await env.exec("apt-get install -y redis", { cwd: "/root", timeoutMs: 600_000 });
const tools = createEnvironmentTools(env);
await env.destroy();
```

Node 20 or newer. No runtime dependencies. Running `starcelld` and the API it serves are documented in the repository README.
