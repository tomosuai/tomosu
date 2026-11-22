export function nextBillingDate(from) {
  const next = new Date(from);
  next.setMonth(next.getMonth() + 1); // expect-finding
  return next;
}
