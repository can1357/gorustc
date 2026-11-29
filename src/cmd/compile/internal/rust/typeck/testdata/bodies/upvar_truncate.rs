// Capture truncation: raw pointer derefs, unions, repr(packed) fields,
// Drop types, shared-reference derefs, `&mut` derefs and move closures
// capturing references.
pub struct Pt {
    pub x: i32,
    pub y: i32,
}

#[repr(packed)]
pub struct Packed {
    pub a: u8,
    pub b: u32,
}

pub struct HasDrop {
    pub inner: Pt,
    pub tag: Tag,
}

pub struct Tag {
    pub id: u32,
}

impl Drop for HasDrop {
    fn drop(&mut self) {}
}

pub union U {
    pub i: u32,
    pub f: f32,
}

pub fn take<T>(_t: T) {}

pub fn raw_ptr_deref(p: *const Pt) -> i32 {
    let c = || unsafe { (*p).x };
    c()
}

pub fn union_field(u: U) -> u32 {
    let c = || unsafe { u.i };
    c()
}

pub fn packed_field_ref(p: Packed) {
    let c = || {
        let _r = &p.a;
    };
    c();
}

pub fn packed_field_assign(mut p: Packed) {
    let mut c = || p.b = 7;
    c();
}

pub fn packed_field_copy(p: Packed) -> u32 {
    let c = || p.b;
    c()
}

pub fn drop_type_move_field(h: HasDrop) {
    let c = move || {
        let _t = &h.tag;
    };
    c();
}

pub fn drop_type_ref_field(h: HasDrop) -> i32 {
    let c = || h.inner.x;
    c()
}

pub fn shared_ref_deref(r: &Pt) -> i32 {
    let c = || r.x + r.y;
    c()
}

pub fn mut_ref_field_write(r: &mut Pt) {
    let mut c = || r.x = 1;
    c();
}

pub fn move_through_ref(r: &Pt) -> i32 {
    let c = move || r.y;
    c()
}

pub fn move_through_mut_ref(r: &mut Pt) {
    let mut c = move || r.x += 1;
    c();
}
