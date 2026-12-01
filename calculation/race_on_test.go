//go:build race

package calculation

// raceEnabled: the tests run with the race detector (the full suite of the CI, race and coverage); the value
// comparisons over many periods then take a selection, the unit tests without it compare all.
const raceEnabled = true
