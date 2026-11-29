fn f(r: &i32, m: &mut (i32, i32), o: Option<String>) -> i32 {
    let &x = r;
    let &mut (ref a, ref mut b) = m;
    *b += 1;
    let mut c = 5;
    c += 1;
    match &o { Some(ref s) => s.len() as i32, None => 0 };
    match o { Some(s @ _) => 1, None => 0 };
    let ref d = 3;
    let n @ 1..=10 = 5 else { return 0 };
    x + *a + c
}
