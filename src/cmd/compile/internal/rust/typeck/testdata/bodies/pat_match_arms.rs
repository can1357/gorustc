// Match expressions: arms of type `!` (return, loop) coerced with the
// others, all arms diverging, an empty match on an uninhabited enum,
// guards, explicit `ref mut` bindings making the scrutinee a mutable
// place, matches on references with mixed `&` and plain arms, and a match
// used as a statement with unit arms.
pub enum Void {}

pub fn never_arm(x: u32) -> u32 {
    let y = match x {
        0 => return 1,
        1 => loop {},
        n => n * 2,
    };
    y
}

pub fn first_arm_never(o: Option<u8>) -> u8 {
    match o {
        None => return 0,
        Some(v) => v,
    }
}

pub fn all_diverge(x: bool) -> u32 {
    match x {
        true => return 1,
        false => loop {},
    }
}

pub fn empty_match(v: Void) -> u32 {
    match v {}
}

pub fn guards(x: Option<i32>) -> i32 {
    match x {
        Some(n) if n > 10 => n,
        Some(n) if n < 0 => -n,
        Some(_) => 1,
        None => 0,
    }
}

pub fn ref_mut_scrutinee(mut t: (u32, u32)) -> u32 {
    match t {
        (ref mut a, b) => {
            *a += b;
        }
    }
    t.0
}

pub fn mixed_ref_arms(r: &Option<u32>) -> u32 {
    match r {
        &None => 0,
        Some(x) => *x,
    }
}

pub fn match_statement(x: u8) {
    match x {
        0 => {}
        _ => (),
    }
}

pub fn arm_coercion(b: bool, s: &'static [u8; 2], t: &'static [u8]) -> &'static [u8] {
    match b {
        true => s,
        false => t,
    }
}
