// The message after "Run all statements". stoppedAt is the 1-based number of
// the statement the run stopped at: the one that failed, or the one that
// never ran because the run was cancelled. 0 means every statement ran.
export function runAllSummary(succeeded: number, total: number, stoppedAt: number): string {
  return `${succeeded} of ${total} statement(s) succeeded${stoppedAt > 0 ? `; stopped at statement ${stoppedAt}` : ""}.`;
}
