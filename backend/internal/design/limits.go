// Package design validates and parses a design run's DESIGN_OUT directory
// (spec §4.3, §5.4). It is a leaf package: stdlib and yaml only.
package design

// Design output limits (spec §4.3). Shared by the prompt contract and ingest.
const (
	MaxFiles         = 50
	MaxFileBytes     = 2 << 20
	MaxTotalBytes    = 10 << 20
	MaxTasks         = 30
	MaxTaskDescBytes = 8 << 10
	// MainDoc is the primary design document, required at the root.
	MainDoc = "spec.md"
	// TasksFile is the reserved proposed-tasks file (spec §5.4).
	TasksFile = "tasks.yaml"
)

// AllowedExts are the artifact extensions a design run may write.
// tasks.yaml is the one allowed .yaml file (TasksFile, root only).
var AllowedExts = []string{".md", ".html", ".png", ".jpg", ".svg", ".txt"}

// Limits bundles the configurable ingest limits.
type Limits struct {
	MaxFiles         int
	MaxFileBytes     int64
	MaxTotalBytes    int64
	MaxTasks         int
	MaxTaskDescBytes int
}

// DefaultLimits returns the spec defaults.
func DefaultLimits() Limits {
	return Limits{MaxFiles, MaxFileBytes, MaxTotalBytes, MaxTasks, MaxTaskDescBytes}
}
