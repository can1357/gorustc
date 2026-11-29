package typeck

// Installs this package's providers in the test front end.

func init() { harnessExtraProviders = append(harnessExtraProviders, Provide) }
