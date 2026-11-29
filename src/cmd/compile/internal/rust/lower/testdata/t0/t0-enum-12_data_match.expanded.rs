#![feature(no_core, lang_items)]
#![no_core]
#![no_main]
#![allow(internal_features)]
#[lang = "pointee_sized"]
trait PointeeSized { }
#[lang = "meta_sized"]
trait MetaSized: PointeeSized { }
#[lang = "sized"]
trait Sized: MetaSized { }
#[lang = "copy"]
trait Copy { }
impl Copy for i32 {}
enum Message {
    Empty,
    Number(i32),
    Pair {
        i: i32,
        j: i32,
    },
}
fn inspect(m: Message) -> (i32, i32) {
    match m {
        Message::Empty => (0, 0),
        Message::Number(n) => (1, n),
        Message::Pair { i, j } => (i, j),
    }
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let (a, b) = inspect(Message::Empty);
    let (c, d) = inspect(Message::Number(27));
    let (e, f) = inspect(Message::Pair { i: 4, j: 8 });
    unsafe {
        printf("enums %d:%d %d:%d %d:%d\n\0" as *const str as *const i8, a, b,
            c, d, e, f);
    }
    0
}
