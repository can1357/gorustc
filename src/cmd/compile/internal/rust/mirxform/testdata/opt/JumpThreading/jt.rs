#![crate_type = "lib"]

#[inline(never)]
pub fn opaque(x: u32) -> u32 { x }

pub fn simple(x: bool) -> u32 {
    let y = if x { 1 } else { 2 };
    if y == 1 { opaque(10) } else { opaque(20) }
}

pub fn not_chain(x: u8) -> u32 {
    let a = x == 0;
    let b = !a;
    if b { opaque(1) } else { opaque(2) }
}

pub fn option_flag(x: Option<u32>) -> u32 {
    let flag = match x { Some(_) => true, None => false };
    if flag { opaque(3) } else { opaque(4) }
}

pub fn three_way(x: u8) -> u32 {
    let y = match x { 0 => 5u8, 1 => 6, _ => 7 };
    match y { 5 => opaque(1), 6 => opaque(2), _ => opaque(3) }
}

pub fn result_ok(x: u32) -> Result<u32, u32> {
    let r = if x > 3 { Ok(x) } else { Err(x) };
    match r { Ok(v) => Ok(v + 1), Err(e) => Err(e) }
}

pub fn loop_header(mut n: u32) -> u32 {
    let mut done = false;
    while !done {
        n = opaque(n);
        if n == 0 { done = true; }
    }
    n
}

pub fn not_join(x: bool, y: u32) -> u32 {
    let a = if x { y == 7 } else { false };
    let b = !a;
    if b { opaque(1) } else { opaque(2) }
}

pub fn ne_chain(x: u8) -> u32 {
    let y = if x == 3 { 9u8 } else { 4u8 };
    if y != 9 { opaque(5) } else { opaque(6) }
}

pub fn costly(x: bool, v: u32) -> u32 {
    let y = if x { 1 } else { 2 };
    let a = v.wrapping_mul(3).wrapping_add(v >> 3).wrapping_mul(v ^ 77).rotate_left(5).wrapping_mul(v | 9).wrapping_sub(v & 3).wrapping_mul(v.wrapping_add(11)).wrapping_mul(v.wrapping_add(12)).wrapping_mul(v.wrapping_add(13)).wrapping_mul(v.wrapping_add(14)).wrapping_mul(v.wrapping_add(15));
    let b = opaque(a) + opaque(a + 1) + opaque(a + 2) + opaque(a + 3);
    if y == 1 { b } else { opaque(b) }
}

pub enum E { A(u8), B(u16), C(u32) }

pub fn set_discr(x: u8) -> u32 {
    let e = if x == 0 { E::B(7) } else if x == 1 { E::C(9) } else { E::A(x) };
    match e { E::A(_) => opaque(1), E::B(_) => opaque(2), E::C(_) => opaque(3) }
}
