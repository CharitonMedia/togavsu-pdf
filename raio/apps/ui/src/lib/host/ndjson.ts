// Togavsu: new file. Reads a newline-delimited JSON stream from `fetch`.
// Job progress comes this way (not EventSource, which can't send the context
// header). Lines may arrive split across chunks; blank lines are skipped.

export async function* readNdjson(
  body: ReadableStream<Uint8Array>,
): AsyncGenerator<unknown, void, undefined> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffered = "";

  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      buffered += decoder.decode(value, { stream: true });
      let newline = buffered.indexOf("\n");
      while (newline !== -1) {
        const line = buffered.slice(0, newline).trim();
        buffered = buffered.slice(newline + 1);
        if (line) {
          yield parseLine(line);
        }
        newline = buffered.indexOf("\n");
      }
    }
    buffered += decoder.decode();
    const last = buffered.trim();
    if (last) {
      yield parseLine(last);
    }
  } finally {
    reader.releaseLock();
  }
}

function parseLine(line: string): unknown {
  try {
    return JSON.parse(line);
  } catch {
    throw new Error("The progress stream sent a line that is not JSON.");
  }
}
