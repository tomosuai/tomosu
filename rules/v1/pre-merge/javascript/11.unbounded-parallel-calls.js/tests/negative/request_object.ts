// `request` here is the incoming request; mapping over its messages is local work.
export async function redactAll(request: { state: { messages: string[] } }) {
  return Promise.all(request.state.messages.map((m) => redact(m)));
}

async function redact(text: string): Promise<string> {
  return text.replace(/\d{4}-\d{4}-\d{4}-\d{4}/g, "[card]");
}
