// Integer/float literal defaulting: i32/f64 fallback, unification through
// later uses, suffixes, negation, casts, expectations from fields and args,
// and the `f32: From<{float}>` fallback to f32.
pub struct P { pub a: u16, pub b: f32 }

fn take_u64(x: u64) -> u64 { x }

pub fn default_int_float() {
    let a = 1;
    let b = 2.0;
    let c = (a, b);
}

pub fn unified_by_later_use() {
    let a = 1;
    let b = 3;
    let c: u8 = a;
    let d = b + 1;
    let e = take_u64(d);
}

pub fn suffixes_and_neg() {
    let a = 1i64;
    let b = -5;
    let c = -2.5f32;
    let d = 7usize;
    let e = -a;
}

pub fn literal_casts() {
    let a = 1 as u8;
    let b = 200 as u8;
    let c = 2.5 as i32;
    let d = -1 as i64;
}

pub fn expected_from_fields_and_args() -> P {
    let x = take_u64(5);
    P { a: 1, b: 2.0 }
}

#[lang = "From"]
pub trait From<T>: Sized {
    fn from(value: T) -> Self;
}

fn into_f32<T>(x: T) -> f32 where f32: From<T> { From::from(x) }

impl From<f32> for f32 { fn from(v: f32) -> f32 { v } }
impl From<f64> for f32 { fn from(v: f64) -> f32 { v as f32 } }

pub fn float_into_f32() -> f32 {
    into_f32(1.0)
}

pub fn int_var_in_array_index() -> i32 {
    let arr = [1, 2, 3];
    let i = 1;
    arr[i]
}
