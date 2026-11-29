
// Type-relative and qualified paths, supertrait resolution, dyn with
// projections, type aliases, nested items.

pub fn loop_forever<T>() -> T {
    loop_forever()
}

pub trait Base {
    type A;
    type B;
}

pub trait Mid: Base {
    type C;
}

pub trait Other {
    type A;
}

#[rustc_dump_clauses]
pub fn tparam<T: Mid>(x: T::A, y: T::C) {}
//~ fn_sig tparam: fn(<T as Base>::A, <T as Mid>::C)

pub fn qualified<T: Base + Other>(x: <T as Other>::A, y: <T as Base>::A) {}
//~ fn_sig qualified: fn(<T as Other>::A, <T as Base>::A)

pub fn where_bound<T>(x: T::B) -> T::A
where
    T: Base,
{
    loop_forever()
}
//~ fn_sig where_bound: fn(<T as Base>::B) -> <T as Base>::A

pub trait UsesSelf: Base {
    #[rustc_dump_item_bounds]
    type D: Iterator<Item = Self::B>;
    fn m(&self) -> Self::A;
    fn n(&self, d: Self::D) -> <Self::D as Iterator>::Item;
}
//~ fn_sig UsesSelf::m: fn(&Self) -> <Self as Base>::A
//~ fn_sig UsesSelf::n: fn(&Self, <Self as UsesSelf>::D) -> <<Self as UsesSelf>::D as Iterator>::Item

impl Base for u8 {
    type A = u16;
    type B = u32;
}

impl Mid for u8 {
    type C = Self::A;
}
//~ type_of {impl#6}::C: <u8 as Base>::A

pub struct W<T>(T);

impl<T: Base> W<T> {
    pub fn get(x: T::B) -> Self {
        loop_forever()
    }
}
//~ fn_sig {impl#7}::get: fn(<T as Base>::B) -> W<T>

impl<T: Mid> Base for W<T> {
    type A = T::C;
    type B = Option<Self::A>;
}
//~ type_of {impl#8}::A: <T as Mid>::C
//~ type_of {impl#8}::B: Option<<W<T> as Base>::A>

#[rustc_dump_clauses]
pub fn dyn_proj<T>(x: &(dyn Mid<A = u8, B = T, C = u32> + Send)) {}
//~ fn_sig dyn_proj: fn(&dyn Mid<A = u8, B = T, C = u32> + Send)

pub trait Dyn2: Base<A = u8> {}
pub fn dyn_super(x: &dyn Dyn2<B = u16>) {}
//~ fn_sig dyn_super: fn(&dyn Dyn2<B = u16>)

pub type Alias<T> = <T as Base>::A;
//~ type_of Alias: <T as Base>::A

#[rustc_dump_clauses]
pub type AliasArr<T, const N: usize> = [W<T>; N];
//~ type_of AliasArr: [W<T>; N]

pub fn use_alias(x: Alias<u8>, y: AliasArr<u8, 4>) {}
//~ fn_sig use_alias: fn(<u8 as Base>::A, [W<u8>; 4])

pub trait Up {
    type X;
}
pub trait Down: Up {
    type X;
}
pub fn shadow<T: Down>(x: T::X) {}
//~ fn_sig shadow: fn(<T as Down>::X)

pub trait Gat {
    type Assoc<U>;
}
pub fn gat<T: Gat>(x: T::Assoc<u8>, y: <T as Gat>::Assoc<T>) {}
//~ fn_sig gat: fn(<T as Gat>::Assoc<u8>, <T as Gat>::Assoc<T>)

pub fn fn_sugar<F: Fn(u8) -> u16, G: FnOnce()>(f: F, g: G) {}
//~ predicates fn_sugar: TraitClause(<F as Sized>, polarity:Positive); TraitClause(<G as Sized>, polarity:Positive); TraitClause(<F as Fn<(u8,)>>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: FnOnce::Output }, args: [F, (u8,)], .. }, Term::Ty(u16)); TraitClause(<G as FnOnce<()>>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: FnOnce::Output }, args: [G, ()], .. }, Term::Ty(()))

pub fn outer<T>(t: T) -> u8 {
    struct Inner<U>(U);
    fn inner_fn(x: Inner<u8>) -> u8 {
        0
    }
    0
}
//~ type_of outer::Inner::0: U
//~ fn_sig outer::inner_fn: fn(outer::Inner<u8>) -> u8
//~ generics outer::Inner: parent=none has_self=false [U]

pub trait Marker {}

#[rustc_dump_clauses]
pub struct DynOrder<T>(T)
where
    dyn Mid<C = u32, A = u8, B = T> + Send: Marker,
    dyn Dyn2<B = u16> + Sync + Send: Marker,
    dyn Send + Sync: Marker,
    dyn Fn(u8) -> T + Send: Marker;
