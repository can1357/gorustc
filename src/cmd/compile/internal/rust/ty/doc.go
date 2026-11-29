// Package ty is the type system data model of the Rust frontend: interned
// types, constants, generic argument lists, predicates, signatures, item
// definitions (ADTs, traits, associated items, generics), instances, and the
// pure operations over them (substitution, folding, visiting, fast reject,
// printing). It is a port of rustc_middle::ty and rustc_type_ir with all
// regions erased.
//
// # Region erasure
//
// gorustc does not check lifetimes, so the model has no regions at all:
//
//   - there are no region types, lifetime generic parameters or lifetime
//     generic arguments; [Generics] and [GenericArgs] hold only types and
//     consts, so argument indices differ from rustc's when an item has
//     lifetime parameters;
//   - there are no binders: rustc's Binder<T> is plain T, and bound or
//     placeholder types/consts do not exist;
//   - outlives predicates do not exist, and subtyping is type equality;
//   - printing therefore never shows late-bound regions: rustc prints a fn
//     item or fn pointer with late-bound lifetimes as
//     `for<'a> fn(&'a String) -> &'a str`, gorustc as
//     `fn(&String) -> &str`. This shows only in MIR dumps (normalized
//     away by the differential tests) and in std::any::type_name of
//     higher-ranked fn types, whose output std documents as unspecified;
//   - `[const] Trait` / `const Trait` bounds are plain trait bounds
//     (HostEffect clauses are not represented).
//
// # Interning
//
// [*Ty], [*Const], [*Predicate], [*FnSig], [*Pattern] and the list types
// ([GenericArgs], [TyList], [ExistentialPredicates], [Clauses]) are hash-consed
// in a process-wide sharded interner: structurally equal values are the same
// pointer, so `==` is structural equality and values can be used as map keys.
// Every interned value carries precomputed [TypeFlags] and a unique id
// ([Ty.ID]). Interning is safe and cheap from any number of goroutines.
// Interned values are immutable.
//
// # Contexts
//
// Operations that need information from the definition table or from queries
// (for example the generics of the parent item, or names for printing) take a
// small interface ([Env], [PrintEnv]) that middle.Ctxt implements; this keeps
// ty free of any dependency on middle.
package ty
