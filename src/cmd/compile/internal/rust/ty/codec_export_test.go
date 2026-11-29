package ty

// ForEachInternedForTest calls f for every interned type, const, argument
// list, predicate and fn signature of the process (in no particular
// order); the codec stress test roundtrips all of them.
func ForEachInternedForTest(tyf func(*Ty), ctf func(*Const), argsf func(GenericArgs), predf func(*Predicate), sigf func(*FnSig)) {
	forEach(&tyMap, tyf)
	forEach(&constTable.m, func(k keyed[constKey, *Const]) { ctf(k.n) })
	forEach(&argsTable.m, func(l *listData[GenericArg]) { argsf(GenericArgs{l}) })
	forEach(&predTable.m, func(k keyed[predKey, *Predicate]) { predf(k.n) })
	forEach(&fnSigTable.m, func(k keyed[fnSigKey, *FnSig]) { sigf(k.n) })
}

func forEach[V any](m *cmap[V], f func(V)) {
	for i := range m.shards {
		b := m.shards[i].buckets.Load()
		if b == nil {
			continue
		}
		for j := range *b {
			for n := (*b)[j].Load(); n != nil; n = n.next {
				f(n.v)
			}
		}
	}
}
