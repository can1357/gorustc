// edition:2018
pub fn f(x: i32, v: Vec<i32>, s: &str, o: Option<i32>) {
    assert!(x > 0);
    assert!(x > 0,);
    assert!(true);
    assert!(x == 1 && v.is_empty() || !s.is_empty());
    assert!(v.iter().map(|e| e * 2).filter(|&e| e > 1).count() == 3);
    assert!({ let y = x + 1; y > 2 });
    assert!((|a: i32| a > 0)(x));
    assert!(if x > 1 { true } else { false });
    assert!(match o { Some(_) => true, None => false });
    assert!(o.is_some_and(|v| v == 3), "message");
    assert!(x > 0, "x was {}", x);
    assert!(x > 0, "x was {x} and {}", s);
    assert!(x > 0, "{}", x);
    assert!(x > 0, "{}", x,);
    assert!(x > 0, "braces {{}} {:?}", v,);
    assert!(s == "a{b}c");
    assert!(unsafe { *v.as_ptr() } == 1);
    assert!(-x < 0 && x as u8 != 3);
    assert!(v[0] < 1 << 3);
    assert!(&v[..] == [1, 2]);
    assert!(x > 0, "{} {}", x, x);
    let _r = || assert!(x != 7);
}
