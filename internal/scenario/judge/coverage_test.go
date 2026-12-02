package judge_test

import (
	"path/filepath"
	"testing"

	"github.com/madskrogh/herald/internal/scenario"
)

// TestTrafficCoversEverything holds the traffic file the baseline names,
// however it was written or captured, to the rules the generator's traffic
// meets (scenario.CheckCoverage).
func TestTrafficCoversEverything(t *testing.T) {
	t.Parallel()
	baseline, err := readBaseline()
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := scenario.ReadTraffic(filepath.Dir(baselineFile), baseline.Traffic.File)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range scenario.CheckCoverage(s) {
		t.Error(err)
	}
}
