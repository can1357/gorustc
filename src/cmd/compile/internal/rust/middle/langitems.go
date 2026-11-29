package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// LangItem is a language item: a definition the compiler knows by its
// `#[lang = "..."]` attribute (rustc LangItem). This is the canonical
// LangItem type of gorustc; the constants are generated from rustc's table
// in langitems_table.go.
type LangItem uint16

// Name returns the attribute value, e.g. "sized".
func (l LangItem) Name() string { return langItemNames[l] }

// String returns the rustc variant name, e.g. "Sized".
func (l LangItem) String() string { return langItemVariants[l] }

var langItemByName = func() map[string]LangItem {
	m := make(map[string]LangItem, NumLangItems)
	for i, n := range langItemNames {
		m[n] = LangItem(i)
	}
	return m
}()

// LangItemFromName returns the lang item with attribute value name.
func LangItemFromName(name string) (LangItem, bool) {
	l, ok := langItemByName[name]
	return l, ok
}

// LangItems is the registry of lang items of the whole program (rustc
// LanguageItems). Build it with NewLangItems and Set, then publish it as
// the result of the get_lang_items query; it is immutable afterwards.
type LangItems struct {
	items   [NumLangItems]base.DefId
	reverse map[base.DefId]LangItem
}

// NewLangItems returns an empty registry.
func NewLangItems() *LangItems {
	l := &LangItems{reverse: map[base.DefId]LangItem{}}
	for i := range l.items {
		l.items[i] = base.NoDef
	}
	return l
}

// Set records def as item. Lang items and definitions are in bijection.
func (l *LangItems) Set(item LangItem, def base.DefId) {
	if prev, ok := l.reverse[def]; ok && prev != item {
		base.Bugf("middle: %v is both lang items %v and %v", def, prev, item)
	}
	if old := l.items[item]; old.IsValid() && old != def {
		base.Bugf("middle: duplicate lang item %v: %v and %v", item, old, def)
	}
	l.items[item] = def
	l.reverse[def] = item
}

// Get returns the definition of item, if defined.
func (l *LangItems) Get(item LangItem) (base.DefId, bool) {
	d := l.items[item]
	return d, d.IsValid()
}

// FromDefId returns the lang item def is, if any.
func (l *LangItems) FromDefId(def base.DefId) (LangItem, bool) {
	i, ok := l.reverse[def]
	return i, ok
}

// DiagnosticItems is the registry of `#[rustc_diagnostic_item = "name"]`
// items of the whole program (rustc DiagnosticItems). Build it with
// NewDiagnosticItems and Set, then publish it as the result of the
// all_diagnostic_items query.
type DiagnosticItems struct {
	byName map[string]base.DefId
	byDef  map[base.DefId]string
}

// NewDiagnosticItems returns an empty registry.
func NewDiagnosticItems() *DiagnosticItems {
	return &DiagnosticItems{byName: map[string]base.DefId{}, byDef: map[base.DefId]string{}}
}

// Set records def as the diagnostic item name.
func (d *DiagnosticItems) Set(name string, def base.DefId) {
	if old, ok := d.byName[name]; ok && old != def {
		base.Bugf("middle: duplicate diagnostic item %q: %v and %v", name, old, def)
	}
	d.byName[name] = def
	d.byDef[def] = name
}

// Get returns the definition of diagnostic item name.
func (d *DiagnosticItems) Get(name string) (base.DefId, bool) {
	def, ok := d.byName[name]
	return def, ok
}

// Name returns the diagnostic item name of def.
func (d *DiagnosticItems) Name(def base.DefId) (string, bool) {
	n, ok := d.byDef[def]
	return n, ok
}

// LangItemsQuery computes the lang item registry (rustc get_lang_items).
var LangItemsQuery = NewQuery[struct{}, *LangItems]("get_lang_items")

// AllDiagnosticItemsQuery computes the diagnostic item registry (rustc
// all_diagnostic_items).
var AllDiagnosticItemsQuery = NewQuery[struct{}, *DiagnosticItems]("all_diagnostic_items")

// LangItems returns the lang item registry.
func (tcx *Ctxt) LangItems() *LangItems {
	if tcx.g.depsOn {
		tcx.recordAllCrateTables(CrateTableLangItems)
	}
	return LangItemsQuery.Get(tcx, struct{}{})
}

// LangItem returns the definition of item, if defined (rustc lang_items().get).
func (tcx *Ctxt) LangItem(item LangItem) (base.DefId, bool) { return tcx.LangItems().Get(item) }

// RequireLangItem returns the definition of item, reporting an error at sp
// if the crate graph does not define it (rustc require_lang_item).
func (tcx *Ctxt) RequireLangItem(item LangItem, sp base.Span) base.DefId {
	d, ok := tcx.LangItem(item)
	if !ok {
		base.Unsupportedf(sp, "requires `%s` lang_item", item.Name())
	}
	return d
}

// IsLangItem reports whether def is item (rustc is_lang_item).
func (tcx *Ctxt) IsLangItem(def base.DefId, item LangItem) bool {
	d, ok := tcx.LangItem(item)
	return ok && d == def
}

// AsLangItem returns the lang item def is, if any (rustc as_lang_item).
func (tcx *Ctxt) AsLangItem(def base.DefId) (LangItem, bool) { return tcx.LangItems().FromDefId(def) }

// FnTraitKind returns the closure kind of the Fn, FnMut and FnOnce traits
// (rustc fn_trait_kind_from_def_id).
func (tcx *Ctxt) FnTraitKind(def base.DefId) (ty.ClosureKind, bool) {
	if l, ok := tcx.AsLangItem(def); ok {
		switch l {
		case LangItemFn:
			return ty.ClosureFn, true
		case LangItemFnMut:
			return ty.ClosureFnMut, true
		case LangItemFnOnce:
			return ty.ClosureFnOnce, true
		}
	}
	return 0, false
}

// AsyncFnTraitKind returns the closure kind of the AsyncFn, AsyncFnMut and
// AsyncFnOnce traits (rustc async_fn_trait_kind_from_def_id).
func (tcx *Ctxt) AsyncFnTraitKind(def base.DefId) (ty.ClosureKind, bool) {
	if l, ok := tcx.AsLangItem(def); ok {
		switch l {
		case LangItemAsyncFn:
			return ty.ClosureFn, true
		case LangItemAsyncFnMut:
			return ty.ClosureFnMut, true
		case LangItemAsyncFnOnce:
			return ty.ClosureFnOnce, true
		}
	}
	return 0, false
}

// IsFnTrait reports whether def is Fn, FnMut or FnOnce.
func (tcx *Ctxt) IsFnTrait(def base.DefId) bool {
	_, ok := tcx.FnTraitKind(def)
	return ok
}

// DiagnosticItems returns the diagnostic item registry.
func (tcx *Ctxt) DiagnosticItems() *DiagnosticItems {
	if tcx.g.depsOn {
		tcx.recordAllCrateTables(CrateTableDiagnosticItems)
	}
	return AllDiagnosticItemsQuery.Get(tcx, struct{}{})
}

// GetDiagnosticItem returns the definition of diagnostic item name (rustc
// get_diagnostic_item).
func (tcx *Ctxt) GetDiagnosticItem(name string) (base.DefId, bool) {
	return tcx.DiagnosticItems().Get(name)
}

// IsDiagnosticItem reports whether def is diagnostic item name.
func (tcx *Ctxt) IsDiagnosticItem(name string, def base.DefId) bool {
	d, ok := tcx.GetDiagnosticItem(name)
	return ok && d == def
}

// GetDiagnosticName returns the diagnostic item name of def.
func (tcx *Ctxt) GetDiagnosticName(def base.DefId) (string, bool) {
	return tcx.DiagnosticItems().Name(def)
}
