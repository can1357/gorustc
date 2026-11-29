// Pick priority: inherent before trait at the same step, by-value before
// autoref before mutable autoref, earlier autoderef steps first, trait
// methods on generic params and trait objects (incl. supertraits).
pub struct S {
    pub n: u32,
}
pub trait Name {
    fn name(&self) -> u32;
    fn only_trait(&self) -> u32 {
        7
    }
}
impl S {
    pub fn name(&self) -> u32 {
        1
    }
}
impl Name for S {
    fn name(&self) -> u32 {
        2
    }
}
pub trait ByRef {
    fn which(&self) -> u32;
}
pub trait ByVal {
    fn which(self) -> u32;
}
impl<'a> ByRef for &'a S {
    fn which(&self) -> u32 {
        10
    }
}
impl<'a> ByVal for &'a S {
    fn which(self) -> u32 {
        20
    }
}
pub trait Mutate {
    fn bump(&mut self) -> u32;
}
impl Mutate for S {
    fn bump(&mut self) -> u32 {
        self.n += 1;
        self.n
    }
}
pub trait Base {
    fn base(&self) -> u32;
}
pub trait Derived: Base {
    fn derived(&self) -> u32;
}
impl Base for S {
    fn base(&self) -> u32 {
        3
    }
}
impl Derived for S {
    fn derived(&self) -> u32 {
        4
    }
}

pub fn inherent_wins(s: S) -> u32 {
    s.name()
}
pub fn trait_only(s: &S) -> u32 {
    s.only_trait()
}
pub fn by_value_on_ref_wins(r: &S) -> u32 {
    r.which()
}
pub fn autoref_on_value(s: S) -> u32 {
    s.which()
}
pub fn autoref_twice(r: &S) -> u32 {
    ByRef::which(&r)
}
pub fn mut_autoref(mut s: S) -> u32 {
    s.bump()
}
pub fn two_phase(mut s: S, v: &mut S) -> u32 {
    v.bump() + s.bump()
}
pub fn on_param<T: Derived>(t: &T) -> u32 {
    t.derived() + t.base()
}
pub fn on_param_value<T: Name>(t: T) -> u32 {
    t.name()
}
pub fn on_dyn(d: &dyn Derived) -> u32 {
    d.derived() + d.base()
}
pub fn on_dyn_mut(d: &mut dyn Mutate) -> u32 {
    d.bump()
}
