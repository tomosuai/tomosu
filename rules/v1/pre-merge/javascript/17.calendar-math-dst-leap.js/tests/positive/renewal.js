export function renewalDate(start) {
  const renewal = new Date(start);
  renewal.setFullYear(renewal.getFullYear() + 1); // expect-finding
  return renewal;
}

export function previousStatementUtc(from) {
  const d = new Date(from);
  d.setUTCMonth(d.getUTCMonth() - 1); // expect-finding
  return d;
}
