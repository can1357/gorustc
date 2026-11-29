#![feature(no_core, lang_items, rustc_attrs, auto_traits, negative_impls, unboxed_closures, fundamental)]
#![feature(associated_type_defaults, trait_alias, extern_types, type_alias_impl_trait, impl_trait_in_assoc_type)]
#![feature(specialization, arbitrary_self_types, stmt_expr_attributes, supertrait_item_shadowing, trivial_bounds, link_llvm_intrinsics)]
#![no_core]
#![allow(dead_code, incomplete_features, internal_features)]

#[lang = "pointee_sized"]
pub trait PointeeSized {}
#[lang = "meta_sized"]
pub trait MetaSized: PointeeSized {}
#[lang = "sized"]
pub trait Sized: MetaSized {}
#[lang = "clone"]
pub trait Clone: Sized {}
#[lang = "copy"]
pub trait Copy: Clone {}
#[lang = "phantom_data"]
pub struct PhantomData<T: PointeeSized>;
#[lang = "fn_once"]
#[rustc_paren_sugar]
#[fundamental]
pub trait FnOnce<Args> {
    #[lang = "fn_once_output"]
    type Output;
}
#[lang = "fn_mut"]
#[rustc_paren_sugar]
#[fundamental]
pub trait FnMut<Args>: FnOnce<Args> {}
#[lang = "fn"]
#[rustc_paren_sugar]
#[fundamental]
pub trait Fn<Args>: FnMut<Args> {}
#[lang = "async_drop"]
pub trait AsyncDrop {}
#[lang = "ResumeTy"]
pub struct ResumeTy(*mut u8);
#[lang = "future_trait"]
pub trait Future {
    #[lang = "future_output"]
    type Output;
}
pub unsafe auto trait Send {}
#[lang = "sync"]
pub unsafe auto trait Sync {}
pub enum Option<T> {
    None,
    Some(T),
}
pub trait Iterator {
    type Item;
    fn next(&mut self) -> Option<Self::Item>;
}
pub trait IntoIterator {
    type Item;
    type IntoIter: Iterator<Item = Self::Item>;
}
pub trait Debug {}
impl Debug for u8 {}
pub trait Default {
    fn default() -> Self;
}
pub struct NonNull<T: ?Sized> {
    pointer: *const T,
}
pub struct Unique<T: ?Sized> {
    pointer: NonNull<T>,
    _marker: PhantomData<T>,
}
#[lang = "owned_box"]
pub struct Box<T: ?Sized>(Unique<T>);
#[lang = "unsize"]
pub trait Unsize<T: PointeeSized>: PointeeSized {}
#[lang = "coerce_unsized"]
pub trait CoerceUnsized<T: PointeeSized> {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<*const U> for *const T {}
#[lang = "deref"]
pub trait Deref {
    #[lang = "deref_target"]
    type Target: ?Sized;
    fn deref(&self) -> &Self::Target;
}
#[lang = "legacy_receiver"]
pub trait LegacyReceiver {}
impl<T: ?Sized> LegacyReceiver for &T {}
impl<T: ?Sized> LegacyReceiver for &mut T {}
impl<T: ?Sized> LegacyReceiver for Box<T> {}
