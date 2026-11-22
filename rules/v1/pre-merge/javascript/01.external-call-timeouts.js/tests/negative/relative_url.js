// A same-origin relative URL only works from a page in the browser.
export async function loadSettings(team) {
  const res = await fetch(`/api/teams/${team}/settings`);
  return res.json();
}
