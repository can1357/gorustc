//@ edition: 2018
// Edition 2018: closures capture whole variables, not disjoint fields.
pub struct P {
    pub x: i32,
    pub y: i32,
}

pub struct NC {
    pub v: i32,
}

pub fn take<T>(_t: T) {}

pub fn whole_var_read(p: P) -> i32 {
    let c = || p.x + 1;
    c()
}

pub fn whole_var_mut(mut p: P) {
    let mut c = || p.y = 2;
    c();
}

pub fn whole_var_move(p: P, n: NC) {
    let c = move || p.x + n.v;
    c();
}

pub fn whole_var_consume_field(p: (NC, i32)) {
    let c = || take(p.0);
    c();
}
