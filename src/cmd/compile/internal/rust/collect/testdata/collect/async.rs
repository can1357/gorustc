// rustc: skip (async lowering needs more of core than the prelude has;
// expectations below were checked by hand against rustc's rules).

pub fn loop_forever<T>() -> T {
    loop_forever()
}

pub async fn async_fn(x: u8) -> u16 {
    loop_forever()
}
//~ fn_sig async_fn: fn(u8) -> impl Future<Output = u16>
//~ explicit_item_bounds async_fn::{opaque#0}: TraitClause(<impl Future<Output = u16> as Sized>, polarity:Positive); TraitClause(<impl Future<Output = u16> as Future>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: Future::Output }, args: [Alias(Alias { kind: Opaque { def_id: async_fn::{opaque#0} }, args: [], .. })], .. }, Term::Ty(u16))
//~ coroutine_kind async_fn::{closure#0}: async fn body

pub fn blocks<T: Copy>(t: T) -> u8 {
    let d = async move { t };
    0
}
//~ coroutine_kind blocks::{closure#0}: async block
//~ generics blocks::{closure#0}: parent=blocks has_self=false [, , , , ]

pub trait AsyncTr {
    async fn m(&self) -> u8;
}
//~ fn_sig AsyncTr::m: fn(&Self) -> impl Future<Output = u8>
