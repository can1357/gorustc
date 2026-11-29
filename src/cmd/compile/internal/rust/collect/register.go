package collect

// Provide registers every provider of package collect with middle.
func Provide() {
	for _, f := range providers {
		f()
	}
}

var providers []func()
