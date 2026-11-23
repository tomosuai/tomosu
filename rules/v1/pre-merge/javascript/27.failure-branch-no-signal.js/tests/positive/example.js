import axios from "axios";

export async function notify(event) {
  try {
    await axios.post("https://notify.internal/send", event, { timeout: 2000 });
  } catch (err) { // expect-finding
  }
}

async function score(item) {
  const res = await fetch(`https://scoring.internal/score/${item.id}`, { signal: AbortSignal.timeout(2000) });
  return (await res.json()).value;
}

export async function enrich(items) {
  for (const item of items) {
    try {
      item.score = await score(item);
    } catch { // expect-finding
      continue;
    }
  }
  return items;
}
