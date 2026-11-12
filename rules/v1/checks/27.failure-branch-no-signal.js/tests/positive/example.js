import axios from "axios";

export async function notify(event) {
  try {
    await axios.post("https://notify.internal/send", event, { timeout: 2000 });
  } catch (err) { // expect-finding
  }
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
