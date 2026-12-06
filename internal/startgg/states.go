package startgg

// Set states as observed from the API (see notes/startgg-api-findings.md).
const (
	SetStateCreated    = 1 // not started
	SetStateInProgress = 2
	SetStateCompleted  = 3
	SetStateCalled     = 6
)

// Phase group states.
const (
	GroupStateNotStarted = 1
	GroupStateStarted    = 2
)

// Slot prereq types.
const (
	PrereqSeed = "seed" // prereqId is a seed ID
	PrereqSet  = "set"  // prereqId is a set ID; prereqPlacement 1 = winner, 2 = loser
	PrereqBye  = "bye"
)
