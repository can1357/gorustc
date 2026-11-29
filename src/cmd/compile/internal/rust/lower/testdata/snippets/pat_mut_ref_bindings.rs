fn f(mut v: Vec<i32>) {
    for x in v.iter_mut() { *x += 1; }
    if let Some(ref mut first) = v.first_mut() { **first = 0; }
    let (mut a, mut b) = (1, 2);
    a += b; b += a;
}
