#![feature(extern_types)]
extern "C" { type Opaque; }
fn f(p: *const Opaque) {}
