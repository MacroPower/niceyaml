package yamltest

import "testing"

// ReportTimePer reports the time that one unit of work takes as the metric
// "ns/<unit>". The count is the number of units that each iteration of the
// benchmark does. The benchmark calls ReportTimePer after its loop:
//
//	for b.Loop() {
//		decodeAll(docs)
//	}
//
//	yamltest.ReportTimePer(b, len(docs), "doc")
func ReportTimePer(b *testing.B, count int, unit string) {
	b.Helper()

	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*count), "ns/"+unit)
}
