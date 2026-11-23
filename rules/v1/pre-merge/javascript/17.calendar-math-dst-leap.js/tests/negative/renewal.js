export function firstOfNextMonth(from) {
  const d = new Date(from);
  d.setMonth(d.getMonth() + 1, 1);
  return d;
}

export function renewalDate(start) {
  const renewal = new Date(start);
  renewal.setFullYear(renewal.getFullYear() + 1, renewal.getMonth(), Math.min(renewal.getDate(), 28));
  return renewal;
}
