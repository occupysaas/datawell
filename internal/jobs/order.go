package jobs

// Cancellation and timeout count as failures. Ignore skipped parents
// unless all were skipped. Columns follow orders in settings.go.
//
// Parents       ALL_SUCCESS ALL_DONE NONE_FAILED AT_LEAST_ONE_SUCCESS ALL_FAILED AT_LEAST_ONE_FAILED
// None              yes       yes       yes              yes             yes             yes
// Only skips         no        no        no               no              no              no
// Successes         yes       yes       yes              yes              no              no
// Failures           no       yes        no               no             yes             yes
// Both               no       yes        no              yes              no             yes
func condition(order string, states []string) bool {
	if len(states) == 0 {
		return true
	}
	var ok, failed bool
	for _, s := range states {
		switch s {
		case "SUCCESS":
			ok = true
		case "FAILED", "TIMEDOUT", "CANCELED":
			failed = true
		}
	}
	switch order {
	case "ALL_DONE":
		return ok || failed
	case "AT_LEAST_ONE_SUCCESS":
		return ok
	case "ALL_FAILED":
		return failed && !ok
	case "AT_LEAST_ONE_FAILED":
		return failed
	default:
		return ok && !failed
	}
}
