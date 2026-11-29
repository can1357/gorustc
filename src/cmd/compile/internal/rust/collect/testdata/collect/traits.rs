
// Traits: supertraits, associated items, GATs, defaults, aliases.

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub trait Simple {}
//~ trait_def Simple: paren_sugar=false auto=false marker=false fundamental=false
//~ super Simple: TraitClause(<Self as MetaSized>, polarity:Positive)

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub trait Super<X, const N: usize = 2>: Clone + Iterator<Item = X>
where
    X: Debug,
{
    #[rustc_dump_item_bounds]
    #[rustc_dump_clauses]
    type A: Iterator<Item = X> + Clone;

    #[rustc_dump_item_bounds]
    type B: ?Sized;

    #[rustc_dump_item_bounds]
    #[rustc_dump_clauses]
    type C = u8;

    const K: usize;

    const D: u8 = 1;

    #[rustc_dump_generics]
    #[rustc_dump_clauses]
    fn method<T: Copy>(&self, t: T) -> Self::A;

    #[rustc_dump_clauses]
    fn provided(self) -> X
    where
        Self: Sized,
    {
        loop_forever()
    }
}
//~ super Super: TraitClause(<Self as MetaSized>, polarity:Positive); TraitClause(<Self as Clone>, polarity:Positive); TraitClause(<Self as Iterator>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: Iterator::Item }, args: [Self], .. }, Term::Ty(X))
//~ assoc Super: type A; type B; type C; const K; const D; fn method (method); fn provided (method)
//~ defaultness Super::A: default
//~ defaultness Super::C: default(has_value)
//~ defaultness Super::provided: default(has_value)
//~ defaultness Super::method: default
//~ type_of Super::C: u8
//~ type_of Super::K: usize
//~ fn_sig Super::method: fn(&Self, T) -> <Self as Super<X, N>>::A
//~ fn_sig Super::provided: fn(Self) -> X

pub fn loop_forever<T>() -> T {
    loop_forever()
}

#[rustc_dump_clauses]
pub trait Gat {
    #[rustc_dump_item_bounds]
    #[rustc_dump_clauses]
    #[rustc_dump_generics]
    type Assoc<'a, T: Copy>: Iterator<Item = T>
    where
        Self: 'a,
        T: Debug;

    #[rustc_dump_clauses]
    type Const<const M: usize>;
}

#[rustc_dump_clauses]
pub trait Sub: Super<u8> + Gat {}
//~ super Sub: TraitClause(<Self as MetaSized>, polarity:Positive); TraitClause(<Self as Super<u8>>, polarity:Positive); TraitClause(<Self as Gat>, polarity:Positive)

#[rustc_dump_clauses]
pub trait SelfSized: Sized {}

#[rustc_dump_clauses]
pub trait WhereSelf
where
    Self: Copy,
{
}
//~ super WhereSelf: TraitClause(<Self as MetaSized>, polarity:Positive); TraitClause(<Self as Copy>, polarity:Positive)

#[rustc_dump_clauses]
pub trait ParamBound<T: Iterator>
where
    T::Item: Clone,
{
}

#[rustc_dump_clauses]
pub trait Alias = Clone + Debug;

#[rustc_dump_clauses]
pub trait AliasGeneric<T> = Iterator<Item = T> + Send
where
    T: Copy;

#[rustc_dump_clauses]
pub unsafe auto trait Auto {}
//~ trait_def Auto: unsafe paren_sugar=false auto=true marker=false fundamental=false
//~ trait_def FnOnce: paren_sugar=true auto=false marker=false fundamental=true

#[rustc_dump_clauses]
pub trait AssocBoundSugar: Iterator<Item: Copy> {}
//~ super AssocBoundSugar: TraitClause(<Self as MetaSized>, polarity:Positive); TraitClause(<Self as Iterator>, polarity:Positive)

#[rustc_dump_clauses]
pub trait FnSuper: Fn(u8) -> u16 {}

pub trait Assoc2 {
    #[rustc_dump_item_bounds]
    type X: Iterator<Item: Clone>;

    #[rustc_dump_item_bounds]
    type Y: IntoIterator<IntoIter = Self::X, Item = u8>;
}

#[rustc_dump_clauses]
pub trait SelfAssocBound
where
    Self::T: Clone,
{
    type T;
}
//~ super SelfAssocBound: TraitClause(<Self as MetaSized>, polarity:Positive)
