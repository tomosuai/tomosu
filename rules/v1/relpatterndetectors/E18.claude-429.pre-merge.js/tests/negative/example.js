import Anthropic from "@anthropic-ai/sdk";

const claude = new Anthropic({ maxRetries: 3 });

export async function assess(profile) {
  return claude.messages.create({
    model: "claude-sonnet-4-5",
    max_tokens: 1024,
    messages: [{ role: "user", content: profile }],
  });
}

export async function assessWithPacing(profile) {
  for (let attempt = 0; attempt < 4; attempt++) {
    try {
      return await claude.messages.create({
        model: "claude-sonnet-4-5",
        max_tokens: 1024,
        messages: [{ role: "user", content: profile }],
      });
    } catch (err) {
      if (err?.status === 400) throw err;
      const retryAfter = Number(err?.headers?.["retry-after"]) || 2 ** attempt;
      await new Promise((r) => setTimeout(r, retryAfter * 1000));
    }
  }
  throw new Error("assessment failed");
}
