fn f() {
    let v = Vec::<i32>::new();
    let p = "5".parse::<i32>();
    let c: Vec<u8> = (0..3).collect::<Vec<u8>>();
    let s = std::mem::size_of::<u64>();
    let d = Default::default();
    let e: i32 = d;
}
