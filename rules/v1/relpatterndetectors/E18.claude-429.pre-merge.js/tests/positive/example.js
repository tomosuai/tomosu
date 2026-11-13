import Anthropic from "@anthropic-ai/sdk";

const claude = new Anthropic();

export async function assess(profile) {
  for (let attempt = 0; attempt < 4; attempt++) { // expect-finding
    try {
      return await claude.messages.create({
        model: "claude-sonnet-4-5",
        max_tokens: 1024,
        messages: [{ role: "user", content: profile }],
      });
    } catch (err) {
      console.warn("claude attempt failed", attempt);
    }
  }
  throw new Error("assessment failed");
}
