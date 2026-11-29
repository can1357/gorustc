#![feature(staged_api, derive_const, const_trait_impl, const_clone, const_cmp)]
#![stable(feature = "t", since = "1.0.0")]

#[derive_const(Clone, PartialEq)]
#[stable(feature = "t", since = "1.0.0")]
pub struct S<T>(T);

#[derive(Clone, Debug)]
#[unstable(feature = "u", issue = "none")]
#[deny(missing_docs)]
#[forbid(unsafe_code)]
#[warn(unused)]
pub enum E {
    A,
}
