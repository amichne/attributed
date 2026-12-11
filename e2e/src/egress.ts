// A forward proxy on 127.0.0.1 that refuses every connection and records its
// target. The agents run with HTTP_PROXY, HTTPS_PROXY, and ALL_PROXY pointing
// here and only loopback exempt, so a request that honours those variables
// fails and leaves a record the test asserts is empty. Codex does honour them:
// this guard caught its plugin sync and analytics before the config turned
// them off. A client that ignores proxy variables is not caught here.
import http from "node:http";

import { listeningPort } from "./json.ts";

export type EgressGuard = {
  readonly proxyUrl: string;
  /** Every remote target an agent tried to reach, as host:port or a URL. */
  readonly attempts: () => readonly string[];
  readonly close: () => Promise<void>;
};

export async function startEgressGuard(): Promise<EgressGuard> {
  const attempts: string[] = [];
  const server = http.createServer((request, response) => {
    attempts.push(`${request.method ?? "?"} ${request.url ?? "?"}`);
    response.writeHead(403, { "content-type": "text/plain" });
    response.end("egress refused by the e2e guard\n");
  });
  server.on("connect", (request: http.IncomingMessage, socket) => {
    attempts.push(`CONNECT ${request.url ?? "?"}`);
    socket.end("HTTP/1.1 403 Forbidden\r\ncontent-length: 0\r\n\r\n");
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const port = listeningPort(server.address(), "the egress guard");
  return {
    proxyUrl: `http://127.0.0.1:${port}`,
    attempts: () => [...attempts],
    close: () =>
      new Promise<void>((resolve) => {
        server.closeAllConnections();
        server.close(() => resolve());
      }),
  };
}
