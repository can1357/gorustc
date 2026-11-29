#![feature(negative_impls, specialization, const_trait_impl, auto_traits)]
struct S;
impl !Send for S {}
trait Tr { fn f(&self); }
impl<T> Tr for T { default fn f(&self) {} }
const trait CT { fn c(&self); }
const impl CT for S { fn c(&self) {} }
auto trait Au {}
