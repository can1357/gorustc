// edition:2021
#![feature(core_intrinsics, generic_assert)]

struct S { a: i32, b: i32 }

fn f(x: i32) -> i32 { x }

pub fn kinds() {
    let a = 1i32;
    let b = [1, 2];
    let s = S { a: 1, b: 2 };
    assert!(a == 1);
    assert!(a + a == 2 && !(a < 0) || -a > 0);
    assert!(f(a) == f(a));
    assert!(b[a as usize] == 2);
    assert!((a, a) == (1, 1));
    assert!([a; 2] == [1, 1]);
    assert!(S { a, ..s }.b == 2);
    assert!(&mut a.clone() == &1);
    assert!(if a == 1 { true } else { false });
    assert!(match a { 1 => true, _ => false });
    assert!((0..a).len() == 1);
    assert!("{\"x\"}\n" != "\t'é'");
    assert!(a == 1, "custom {}", a);
    assert!(true);
}
