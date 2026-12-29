// Togavsu: new file. A fake module API for the host layer's unit tests.

export interface RecordedRequest {
  url: string;
  method: string;
  headers: Headers;
  body: Uint8Array | null;
}

export type Route = (request: RecordedRequest) => Response | Promise<Response>;

export function jsonResponse(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

export function errorResponse(status: number, code: string, message = code, details?: unknown): Response {
  return jsonResponse({ error: { code, message, details } }, status);
}

export function ndjsonResponse(lines: readonly unknown[], chunkSplits = 3): Response {
  const text = lines.map((line) => JSON.stringify(line)).join("\n") + "\n";
  const bytes = new TextEncoder().encode(text);
  const size = Math.max(1, Math.ceil(bytes.length / chunkSplits));
  return new Response(
    new ReadableStream<Uint8Array>({
      start(controller) {
        for (let offset = 0; offset < bytes.length; offset += size) {
          controller.enqueue(bytes.slice(offset, offset + size));
        }
        controller.close();
      },
    }),
    { status: 200, headers: { "Content-Type": "application/x-ndjson" } },
  );
}

/** Routes by "METHOD /path" (path without the query string). */
export function createFakeFetch(routes: Record<string, Route>) {
  const requests: RecordedRequest[] = [];
  const fetch = async (input: string, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(input, "http://module.test/");
    let body: Uint8Array | null = null;
    if (init.body instanceof Blob) {
      body = new Uint8Array(await init.body.arrayBuffer());
    } else if (typeof init.body === "string") {
      body = new TextEncoder().encode(init.body);
    }
    const request: RecordedRequest = {
      url: input,
      method: (init.method ?? "GET").toUpperCase(),
      headers: new Headers(init.headers),
      body,
    };
    requests.push(request);
    const key = `${request.method} ${url.pathname}`;
    const route = routes[key];
    if (!route) {
      return errorResponse(404, "NOT_FOUND", `no route for ${key}`);
    }
    return route(request);
  };
  return { fetch, requests };
}

export function bodyJson(request: RecordedRequest): unknown {
  return request.body ? JSON.parse(new TextDecoder().decode(request.body)) : null;
}
