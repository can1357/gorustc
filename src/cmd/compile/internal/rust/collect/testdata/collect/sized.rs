
// Every implicit sizedness bound.

#[rustc_dump_clauses]
pub fn default_sized<T>(t: T) {}

#[rustc_dump_clauses]
pub fn maybe<T: ?Sized>(t: &T) {}

#[rustc_dump_clauses]
pub fn maybe_where<T>(t: &T)
where
    T: ?Sized,
{
}

#[rustc_dump_clauses]
pub fn maybe_plus<T: ?Sized + Debug>(t: &T) {}

#[rustc_dump_clauses]
pub fn pointee<T: PointeeSized>(t: *const T) {}

#[rustc_dump_clauses]
pub fn meta<T: MetaSized + Debug>(t: &T) {}

#[rustc_dump_clauses]
pub fn explicit<T: Sized>(t: T) {}

#[rustc_dump_clauses]
pub fn explicit_where<T: Debug>(t: T)
where
    T: Sized,
{
}

#[rustc_dump_clauses]
pub fn maybe_and_meta<T: ?Sized + MetaSized>(t: &T) {}

#[rustc_dump_clauses]
pub trait TraitDefault {}

#[rustc_dump_clauses]
pub trait TraitSized: Sized {}

#[rustc_dump_clauses]
pub trait TraitPointee: PointeeSized {}

#[rustc_dump_clauses]
pub trait TraitMeta: MetaSized + Debug {}

pub trait AssocSizes {
    #[rustc_dump_item_bounds]
    type Default;
    #[rustc_dump_item_bounds]
    type Maybe: ?Sized;
    #[rustc_dump_item_bounds]
    type Pointee: PointeeSized;
    #[rustc_dump_item_bounds]
    type MetaDebug: MetaSized + Debug;
    #[rustc_dump_item_bounds]
    #[rustc_dump_clauses]
    type Gat<T, U: ?Sized>;
    #[rustc_dump_clauses]
    fn method<T>(&self, t: T)
    where
        Self: Sized;
}

pub struct S<T: ?Sized>(*const T);

#[rustc_dump_clauses]
impl<T: ?Sized, U> S<(U, *const T)> {}

#[rustc_dump_clauses]
pub fn impl_arg(x: &(impl Debug + ?Sized), y: impl Clone) {}

#[rustc_dump_clauses]
pub trait AliasMaybe = Debug + ?Sized;

#[rustc_dump_clauses]
pub trait AliasPlain = Debug;

#[rustc_dump_clauses]
pub enum WithMaybe<T: ?Sized, U: PointeeSized> {
    A(*const T, *const U),
}
