/** The day before which every run goes that the server deletes until tonight, when runs are
 * kept for so many days. The server counts days of 24 hours, and a day on which the clocks
 * change is longer or shorter than that. */
export function deletedBefore(now: Date, days: number) {
  const cutoff = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).getTime() - days * 86_400_000
  const day = new Date(cutoff)
  day.setHours(0, 0, 0, 0)
  if (day.getTime() < cutoff) day.setDate(day.getDate() + 1)
  return day
}
