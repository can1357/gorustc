package base

// Test-only access to the hygiene tables for package base_test.

// HygieneCountsForTest returns the number of expansions and contexts
// allocated so far.
func HygieneCountsForTest() (nexpn, nctxt uint32) {
	initHygiene()
	hyg.expnMu.Lock()
	nexpn = hyg.nexpn
	hyg.expnMu.Unlock()
	hyg.ctxtMu.Lock()
	nctxt = hyg.nctxt
	hyg.ctxtMu.Unlock()
	return
}

// ExpnHasDataForTest reports whether x's data has been set.
func ExpnHasDataForTest(x ExpnId) bool { return expnSlot(x).Load() != nil }

// DeriveOwnerForTest returns the crate an encoder attributes native
// expansion x to.
func DeriveOwnerForTest(sm *SourceMap, x ExpnId) (CrateNum, bool) {
	encodeMu.Lock()
	defer encodeMu.Unlock()
	return (&SpanEncoder{sm: sm}).deriveOwner(x)
}

// FilesForTest returns the files e has referenced.
func (e *SpanEncoder) FilesForTest() []*SourceFile { return e.files }
