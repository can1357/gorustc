// Capture kinds (by ref, by mut ref, by value) and closure kind inference,
// including calls of local closures resolved after upvar analysis.
pub struct Tok {
    pub n: i32,
}

pub fn take<T>(_t: T) {}

pub fn by_ref() -> i32 {
    let a = 1;
    let c = || a + 1;
    c()
}

pub fn by_mut_ref() -> i32 {
    let mut n = 0;
    let mut inc = || n += 1;
    inc();
    inc();
    n
}

pub fn by_value_consume() {
    let t = Tok { n: 1 };
    let c = || take(t);
    c();
}

pub fn move_copy() -> i32 {
    let a = 5;
    let c = move || a * 2;
    c() + a
}

pub fn move_non_copy() {
    let t = Tok { n: 3 };
    let c = move || {
        let _r = &t;
    };
    c();
}

pub fn kind_fnmut_assign_field() -> i32 {
    let mut t = Tok { n: 0 };
    let mut set = |v: i32| t.n = v;
    set(4);
    t.n
}

pub fn copy_field_read() -> i32 {
    let t = Tok { n: 9 };
    let get = || t.n;
    get()
}
