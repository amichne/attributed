// A canned model provider on 127.0.0.1. It answers the OpenAI Responses API
// (Codex) and the Chat Completions API (Copilot BYOK) from a fixed script and
// never forwards anything. Each reply is chosen from the request itself: the
// turn marker in the latest user message and the number of tool results after
// it. A retried request gets the same reply, and a request the script does not
// cover gets HTTP 500 and is recorded as a violation.
import http from "node:http";

import { isRecord, listeningPort } from "./json.ts";

/** Names one scripted user turn; the prompt carries it as `[e2e-turn:<name>]`. */
export type TurnMarker = string & { readonly __brand: "TurnMarker" };

export function turnMarker(name: string): TurnMarker {
  if (!/^[a-z0-9-]+$/.test(name)) throw new Error(`turn marker must be lowercase kebab case: ${name}`);
  return name as TurnMarker;
}

export function promptFor(marker: TurnMarker, text: string): string {
  return `[e2e-turn:${marker}] ${text}`;
}

/** One model reply. */
export type CannedReply =
  /** A Responses API custom tool call whose input is free text, such as Codex apply_patch. */
  | { readonly kind: "freeform-tool"; readonly name: string; readonly input: string }
  /** A function tool call with JSON arguments. */
  | { readonly kind: "function-tool"; readonly name: string; readonly args: Readonly<Record<string, unknown>> }
  /** A final assistant message that ends the turn. */
  | { readonly kind: "message"; readonly text: string };

export type TurnScript = { readonly marker: TurnMarker; readonly replies: readonly CannedReply[] };

type Wire = "responses" | "chat-completions";

/** A model request the server answered from the script. */
export type ServedRequest = { readonly wire: Wire; readonly marker: TurnMarker; readonly step: number };

export type CannedModel = {
  /** Base URL ending in /v1, for provider configuration. */
  readonly baseUrl: string;
  readonly served: () => readonly ServedRequest[];
  readonly violations: () => readonly string[];
  readonly close: () => Promise<void>;
};

/** What the server reads from a request body. */
type ParsedRequest = {
  readonly marker: TurnMarker | undefined;
  readonly toolResultsAfterMarker: number;
  readonly offeredTools: ReadonlySet<string>;
  readonly streaming: boolean;
};

export async function startCannedModel(script: readonly TurnScript[]): Promise<CannedModel> {
  const turns = new Map(script.map((turn) => [turn.marker, turn.replies]));
  const served: ServedRequest[] = [];
  const violations: string[] = [];
  let sequence = 0;

  const server = http.createServer((request, response) => {
    const chunks: Buffer[] = [];
    request.on("data", (chunk: Buffer) => chunks.push(chunk));
    request.on("end", () => {
      const wire = wireOf(request.method, request.url);
      if (wire === undefined) {
        violations.push(`unscripted endpoint ${request.method} ${request.url}`);
        respondError(response, 404, "the canned model serves only /v1/responses and /v1/chat/completions");
        return;
      }
      const parsed = parseRequest(wire, Buffer.concat(chunks).toString("utf8"));
      if (typeof parsed === "string") {
        violations.push(`${wire}: ${parsed}`);
        respondError(response, 500, parsed);
        return;
      }
      const reply = selectReply(turns, parsed);
      if (typeof reply === "string") {
        violations.push(`${wire}: ${reply}`);
        respondError(response, 500, reply);
        return;
      }
      served.push({ wire, marker: reply.marker, step: parsed.toolResultsAfterMarker });
      sequence += 1;
      const id = `canned-${sequence}`;
      switch (wire) {
        case "responses":
          writeResponsesStream(response, id, reply.reply);
          return;
        case "chat-completions": {
          const failure = writeChatCompletion(response, id, reply.reply, parsed.streaming);
          if (failure !== undefined) violations.push(`${wire}: ${failure}`);
          return;
        }
      }
    });
  });

  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const port = listeningPort(server.address(), "the canned model");
  return {
    baseUrl: `http://127.0.0.1:${port}/v1`,
    served: () => [...served],
    violations: () => [...violations],
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

function wireOf(method: string | undefined, url: string | undefined): Wire | undefined {
  if (method !== "POST" || url === undefined) return undefined;
  const path = url.split("?")[0];
  if (path === "/v1/responses") return "responses";
  if (path === "/v1/chat/completions") return "chat-completions";
  return undefined;
}

function selectReply(
  turns: ReadonlyMap<TurnMarker, readonly CannedReply[]>,
  request: ParsedRequest,
): { readonly marker: TurnMarker; readonly reply: CannedReply } | string {
  if (request.marker === undefined) return "no user message carries an [e2e-turn:<name>] marker";
  const replies = turns.get(request.marker);
  if (replies === undefined) return `no script for turn ${request.marker}`;
  const reply = replies[request.toolResultsAfterMarker];
  if (reply === undefined) {
    return `turn ${request.marker} has ${replies.length} replies; request follows ${request.toolResultsAfterMarker} tool results`;
  }
  switch (reply.kind) {
    case "freeform-tool":
    case "function-tool":
      if (!request.offeredTools.has(reply.name)) {
        return `turn ${request.marker} calls ${reply.name}, which the agent did not offer: ${[...request.offeredTools].sort().join(", ")}`;
      }
      return { marker: request.marker, reply };
    case "message":
      return { marker: request.marker, reply };
  }
}

const markerPattern = /\[e2e-turn:([a-z0-9-]+)\]/;

function parseRequest(wire: Wire, body: string): ParsedRequest | string {
  let json: unknown;
  try {
    json = JSON.parse(body);
  } catch {
    return "request body is not JSON";
  }
  if (!isRecord(json)) return "request body is not a JSON object";
  switch (wire) {
    case "responses":
      return parseResponsesRequest(json);
    case "chat-completions":
      return parseChatRequest(json);
  }
}

function parseResponsesRequest(body: Record<string, unknown>): ParsedRequest | string {
  const input = body["input"];
  if (!Array.isArray(input)) return "responses request has no input array";
  let markerIndex = -1;
  let marker: TurnMarker | undefined;
  input.forEach((item: unknown, index) => {
    if (!isRecord(item) || item["role"] !== "user") return;
    const found = markerIn(textOf(item["content"]));
    if (found !== undefined) {
      markerIndex = index;
      marker = found;
    }
  });
  const toolResults = input
    .slice(markerIndex + 1)
    .filter((item: unknown) => isRecord(item) && (item["type"] === "function_call_output" || item["type"] === "custom_tool_call_output")).length;
  return { marker, toolResultsAfterMarker: toolResults, offeredTools: toolNames(body["tools"]), streaming: body["stream"] === true };
}

function parseChatRequest(body: Record<string, unknown>): ParsedRequest | string {
  const messages = body["messages"];
  if (!Array.isArray(messages)) return "chat request has no messages array";
  let markerIndex = -1;
  let marker: TurnMarker | undefined;
  messages.forEach((message: unknown, index) => {
    if (!isRecord(message) || message["role"] !== "user") return;
    const found = markerIn(textOf(message["content"]));
    if (found !== undefined) {
      markerIndex = index;
      marker = found;
    }
  });
  const toolResults = messages.slice(markerIndex + 1).filter((message: unknown) => isRecord(message) && message["role"] === "tool").length;
  return { marker, toolResultsAfterMarker: toolResults, offeredTools: toolNames(body["tools"]), streaming: body["stream"] === true };
}

function markerIn(text: string): TurnMarker | undefined {
  const match = markerPattern.exec(text);
  return match?.[1] === undefined ? undefined : turnMarker(match[1]);
}

/** Joins the text of a message content field, which is a string or a list of parts. */
function textOf(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part: unknown) => (isRecord(part) && typeof part["text"] === "string" ? part["text"] : "")).join("\n");
}

/** Names of the tools a request offers: Responses tools carry `name`, chat tools `function.name`. */
function toolNames(tools: unknown): ReadonlySet<string> {
  const names = new Set<string>();
  if (!Array.isArray(tools)) return names;
  for (const tool of tools) {
    if (!isRecord(tool)) continue;
    if (typeof tool["name"] === "string") names.add(tool["name"]);
    const fn = tool["function"];
    if (isRecord(fn) && typeof fn["name"] === "string") names.add(fn["name"]);
  }
  return names;
}

function writeResponsesStream(response: http.ServerResponse, id: string, reply: CannedReply): void {
  const events: Record<string, unknown>[] = [{ type: "response.created", response: { id } }, { type: "response.output_item.done", item: responsesItem(id, reply) }];
  events.push({
    type: "response.completed",
    response: { id, usage: { input_tokens: 1, input_tokens_details: null, output_tokens: 1, output_tokens_details: null, total_tokens: 2 } },
  });
  response.writeHead(200, { "content-type": "text/event-stream" });
  for (const event of events) response.write(`event: ${String(event["type"])}\ndata: ${JSON.stringify(event)}\n\n`);
  response.end();
}

function responsesItem(id: string, reply: CannedReply): Record<string, unknown> {
  switch (reply.kind) {
    case "freeform-tool":
      return { type: "custom_tool_call", call_id: `call-${id}`, name: reply.name, input: reply.input };
    case "function-tool":
      return { type: "function_call", call_id: `call-${id}`, name: reply.name, arguments: JSON.stringify(reply.args) };
    case "message":
      return { type: "message", role: "assistant", id: `msg-${id}`, content: [{ type: "output_text", text: reply.text }] };
  }
}

/** Writes a non-streaming chat completion, or returns why the reply cannot be sent. */
function writeChatCompletion(response: http.ServerResponse, id: string, reply: CannedReply, streaming: boolean): string | undefined {
  if (streaming) {
    respondError(response, 500, "the canned model answers chat completions without streaming only");
    return "a chat completion asked for streaming, which the script does not cover";
  }
  let message: Record<string, unknown>;
  let finish: "tool_calls" | "stop";
  switch (reply.kind) {
    case "freeform-tool":
      respondError(response, 500, `freeform tool ${reply.name} has no chat completions form`);
      return `freeform tool ${reply.name} was scripted for the chat completions wire`;
    case "function-tool":
      message = {
        role: "assistant",
        content: null,
        tool_calls: [{ id: `call_${id}`, type: "function", function: { name: reply.name, arguments: JSON.stringify(reply.args) } }],
      };
      finish = "tool_calls";
      break;
    case "message":
      message = { role: "assistant", content: reply.text };
      finish = "stop";
      break;
  }
  response.writeHead(200, { "content-type": "application/json" });
  response.end(
    JSON.stringify({
      id,
      object: "chat.completion",
      created: 0,
      model: "canned",
      choices: [{ index: 0, message, finish_reason: finish }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
    }),
  );
  return undefined;
}

function respondError(response: http.ServerResponse, status: number, message: string): void {
  response.writeHead(status, { "content-type": "application/json" });
  response.end(JSON.stringify({ error: { message: `canned model: ${message}`, type: "canned_model_error" } }));
}
