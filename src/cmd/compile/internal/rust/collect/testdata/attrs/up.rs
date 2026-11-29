// Probe: upvars of nested closures (captured by reference: 8 bytes each).
fn main() {
    let a = 1u64; let b = 2u64; let c = 3u64;
    let outer = || { let inner = || a + b; inner() };
    println!("outer {}", std::mem::size_of_val(&outer));
    let param = |x: u64| { let i = || x + c; i() };
    println!("param {}", std::mem::size_of_val(&param));
    let deep = || { let l = 5u64; let m = || move || a + l; m()() };
    println!("deep {}", std::mem::size_of_val(&deep));
    let shadow = || { let a = 7u64; a + b };
    println!("shadow {}", std::mem::size_of_val(&shadow));
    let _ = (outer(), param(1), deep(), shadow());
}
