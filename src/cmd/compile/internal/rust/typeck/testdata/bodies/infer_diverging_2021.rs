//@ edition: 2021
// Edition 2021 copy of infer_diverging: diverging (never type) fallback: `return`/`loop {}` as values, empty
// matches, `-> !` calls in if branches.
pub enum Void {}

fn never() -> ! { loop {} }

pub fn let_return() {
    let x = return;
}

pub fn empty_match(v: Void) -> i32 {
    match v {}
}

pub fn never_in_branch(c: bool) -> u8 {
    let x = if c { 3 } else { never() };
    x
}

pub fn never_branch_unconstrained(c: bool) {
    let x = if c { never() } else { never() };
}

pub fn loop_value() -> u32 {
    let a = loop {};
}

pub fn never_arg(c: bool) {
    let v = match c { true => return, false => never() };
}

pub fn block_tail_return() -> i64 {
    let y = { return 5 };
}
