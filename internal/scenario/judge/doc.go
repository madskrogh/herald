// Package judge holds the tests that judge Herald: the scenario's run
// (TestScenario), the traffic file's coverage, and what the harness imports
// and the run's binary holds.
// They are a package of their own so that the scenario's other tests, which
// change with Herald, aren't built into the run's binary
// (docs/testing.md, "Check changes").
package judge
