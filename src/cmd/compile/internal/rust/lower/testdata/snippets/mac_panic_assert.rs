fn f(x: i32) {
    assert!(x > 0);
    assert!(x > 0, "x was {}", x);
    assert_eq!(x, 1);
    assert_ne!(x, 2, "msg");
    debug_assert!(x < 100);
    if x == 3 { panic!("boom {}", x); }
    if x == 4 { panic!(); }
    if x == 5 { unreachable!("never {x}"); }
    if x == 6 { todo!(); }
    if x == 7 { unimplemented!("later"); }
}
