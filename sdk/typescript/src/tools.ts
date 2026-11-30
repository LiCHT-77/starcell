import type { Environment } from "./client.ts";

export type JSONSchema = {
  type: "object";
  properties: Record<string, { type: string; description: string }>;
  required: string[];
};

export type EnvironmentTool = {
  name: string;
  description: string;
  inputSchema: JSONSchema;
  execute: (input: Record<string, unknown>) => Promise<string>;
};

function str(input: Record<string, unknown>, key: string): string {
  const value = input[key];
  if (typeof value !== "string" || value === "") {
    throw new Error(`tool input ${key} must be a non-empty string`);
  }
  return value;
}

function optionalStr(input: Record<string, unknown>, key: string): string | undefined {
  const value = input[key];
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "string") throw new Error(`tool input ${key} must be a string`);
  return value;
}

/**
 * Tools that an agent harness running outside the environment can hand to a
 * model. Every call lands in the environment runtime, so the harness process
 * never touches the host filesystem on the model's behalf.
 */
export function createEnvironmentTools(env: Environment): EnvironmentTool[] {
  return [
    {
      name: "bash",
      description: "Run a shell command inside the environment and return its output.",
      inputSchema: {
        type: "object",
        properties: {
          command: { type: "string", description: "Shell command to run." },
          cwd: { type: "string", description: "Working directory inside the environment." },
        },
        required: ["command"],
      },
      execute: async (input) => {
        const result = await env.exec(str(input, "command"), { cwd: optionalStr(input, "cwd") });
        const parts = [result.stdout, result.stderr].filter((p) => p !== "");
        if (result.truncated) parts.push("[output truncated]");
        const output = parts.join("\n");
        return result.exitCode === 0 ? output : `exit ${result.exitCode}\n${output}`;
      },
    },
    {
      name: "read",
      description: "Read a file from the environment.",
      inputSchema: {
        type: "object",
        properties: { path: { type: "string", description: "Absolute path in the environment." } },
        required: ["path"],
      },
      execute: (input) => env.files.read(str(input, "path")),
    },
    {
      name: "write",
      description: "Write a file in the environment, creating parent directories.",
      inputSchema: {
        type: "object",
        properties: {
          path: { type: "string", description: "Absolute path in the environment." },
          content: { type: "string", description: "Full file content." },
        },
        required: ["path", "content"],
      },
      execute: async (input) => {
        const path = str(input, "path");
        await env.files.write(path, String(input.content ?? ""));
        return `wrote ${path}`;
      },
    },
    {
      name: "edit",
      description: "Replace an exact, unique string in a file in the environment.",
      inputSchema: {
        type: "object",
        properties: {
          path: { type: "string", description: "Absolute path in the environment." },
          oldText: { type: "string", description: "Exact text to replace, unique in the file." },
          newText: { type: "string", description: "Replacement text." },
        },
        required: ["path", "oldText", "newText"],
      },
      execute: async (input) => {
        const path = str(input, "path");
        const oldText = str(input, "oldText");
        const newText = String(input.newText ?? "");
        const current = await env.files.read(path);
        const occurrences = current.split(oldText).length - 1;
        if (occurrences !== 1) {
          throw new Error(`oldText matched ${occurrences} times in ${path}, expected exactly 1`);
        }
        await env.files.write(path, current.replace(oldText, newText));
        return `edited ${path}`;
      },
    },
    {
      name: "list",
      description: "List a directory in the environment.",
      inputSchema: {
        type: "object",
        properties: { path: { type: "string", description: "Absolute path in the environment." } },
        required: ["path"],
      },
      execute: async (input) => {
        const entries = await env.files.list(str(input, "path"));
        return entries.map((e) => (e.dir ? `${e.name}/` : `${e.name} ${e.size}`)).join("\n");
      },
    },
  ];
}
