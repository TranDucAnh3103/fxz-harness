package version

// Build metadata injected via -ldflags during CI/CD builds.
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildDate = "unknown"
)
