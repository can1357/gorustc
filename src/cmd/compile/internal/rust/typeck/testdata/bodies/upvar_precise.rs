// Edition 2021+ precise disjoint captures: fields, nested fields, tuple
// fields, ancestor/descendant merging and capture ordering by field.
pub struct Inner {
    pub x: i32,
    pub y: i32,
}

pub struct Outer {
    pub a: Inner,
    pub b: u8,
    pub name: Name,
}

pub struct Name {
    pub len: usize,
}

pub fn take<T>(_t: T) {}

pub fn disjoint_fields(o: Outer) -> i32 {
    let mut o = o;
    let mut c = || {
        o.b += 1;
        o.a.x
    };
    c()
}

pub fn descendant_then_ancestor(o: Outer) {
    let c = || {
        let _x = &o.a.x;
        let _a = &o.a;
    };
    c();
}

pub fn ancestor_mut_and_descendant_read(mut o: Outer) {
    let mut c = || {
        let _x = o.a.y;
        let _m = &mut o.a;
    };
    c();
}

pub fn field_order_sorted(o: Outer) {
    let c = || {
        let _n = &o.name;
        let _b = &o.b;
        let _x = &o.a.x;
    };
    c();
}

pub fn tuple_fields(t: (Name, u8)) {
    let c = || {
        take(t.0);
        let _b = t.1;
    };
    c();
}

pub fn move_out_of_field(o: Outer) {
    let c = || take(o.name);
    c();
}
