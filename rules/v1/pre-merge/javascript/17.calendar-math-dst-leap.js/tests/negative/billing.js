import { addMonths } from "date-fns";

export function nextBillingDate(from) {
  return addMonths(new Date(from), 1);
}
