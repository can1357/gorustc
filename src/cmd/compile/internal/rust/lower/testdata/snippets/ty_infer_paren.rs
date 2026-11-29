fn f() {
    let a: Vec<_> = Vec::new();
    let b: (_, _) = (1, 2);
    let c: &(dyn Fn() + Send) = &|| ();
    let d = Vec::<_>::with_capacity(1);
    let e: [_; 2] = [1, 2];
}
