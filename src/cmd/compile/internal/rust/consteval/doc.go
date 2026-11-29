// Package consteval is gorustc's compile-time MIR interpreter (a port of
// rustc_const_eval's interpreter and const_eval modules): it evaluates
// consts, statics, promoteds, inline/anon consts and const generic
// arguments to interned allocations with relocations, converts between
// values and value trees, and builds vtable and caller-location
// allocations. It only provides queries declared in package middle; call
// [Provide] once at startup to register the providers.
package consteval
