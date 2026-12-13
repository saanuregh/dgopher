package audit

// SetTrafficLimits changes how much traffic waits and how much is written
// at once, for a test; the returned func puts them back.
func SetTrafficLimits(max, batch int) func() {
	oldMax, oldBatch := trafficMax, trafficBatch
	trafficMax, trafficBatch = max, batch
	return func() { trafficMax, trafficBatch = oldMax, oldBatch }
}

// SetReclaimThresholds lowers the SQLite freelist reclamation thresholds
// for a test; the returned func restores them.
func SetReclaimThresholds(fullMin, incMin int64) func() {
	oldFull, oldInc := reclaimFullMinBytes, reclaimIncMinBytes
	reclaimFullMinBytes, reclaimIncMinBytes = fullMin, incMin
	return func() { reclaimFullMinBytes, reclaimIncMinBytes = oldFull, oldInc }
}
