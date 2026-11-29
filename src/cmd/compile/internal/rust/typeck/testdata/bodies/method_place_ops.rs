// Overloaded index and deref with the mutable fix-up: `v[i] = x`,
// `v[i] += x`, `&mut v[i]`, `*p += 1`, `*p = x`, method calls through
// IndexMut/DerefMut, builtin slice/array indexing.
pub struct Vec3 {
    pub a: [u32; 3],
}
impl Index<usize> for Vec3 {
    type Output = u32;
    fn index(&self, i: usize) -> &u32 {
        &self.a[i]
    }
}
impl IndexMut<usize> for Vec3 {
    fn index_mut(&mut self, i: usize) -> &mut u32 {
        &mut self.a[i]
    }
}
pub struct Cell<T> {
    pub t: T,
}
impl<T> Deref for Cell<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.t
    }
}
impl<T> DerefMut for Cell<T> {
    fn deref_mut(&mut self) -> &mut T {
        &mut self.t
    }
}
pub struct Pt {
    pub x: u32,
}
impl Pt {
    pub fn inc(&mut self) {
        self.x += 1;
    }
}

pub fn index_read(v: &Vec3) -> u32 {
    v[1]
}
pub fn index_assign(mut v: Vec3) {
    v[0] = 3;
}
pub fn index_compound(mut v: Vec3) {
    v[2] += 4;
}
pub fn index_borrow_mut(v: &mut Vec3) -> &mut u32 {
    &mut v[1]
}
pub fn deref_compound(mut c: Cell<u32>) -> u32 {
    *c += 1;
    *c
}
pub fn deref_assign(c: &mut Cell<u32>) {
    **c = 9;
}
pub fn deref_method_mut(mut c: Cell<Pt>) {
    (*c).inc();
    c.inc();
}
pub fn index_through_deref(mut c: Cell<Vec3>) -> u32 {
    c[0] = 1;
    c[1]
}
pub fn field_assign_through_deref(mut c: Cell<Pt>) {
    c.x = 2;
}
pub fn builtin_slice_index(s: &mut [u32], i: usize) -> u32 {
    s[i] = 1;
    s[0]
}
pub fn builtin_array_index(mut a: [u32; 4]) -> u32 {
    a[3] = 2;
    a[0]
}

// Indexing with a `&&K` key: the target `&?Q` is structured by selecting
// `K: Borrow<?Q>` before the coercion (rustc demand_coerce_diag), so the
// key is dereferenced twice and reborrowed.
pub struct Map<K>(K);

pub trait Borrow2<Q: ?Sized> {
    fn borrow2(&self) -> &Q;
}

impl<T> Borrow2<T> for T {
    fn borrow2(&self) -> &T {
        self
    }
}

impl<'a, K: Borrow2<Q>, Q> Index<&'a Q> for Map<K> {
    type Output = u32;
    fn index(&self, _q: &Q) -> &u32 {
        &5
    }
}

pub fn index_by_double_ref<K>(m: &Map<K>, key: &&K) -> u32 {
    m[key]
}

// A compound assignment on a scalar element of an overloaded index uses
// IndexMut (the `*_assign` autoref makes the place mutable), also when the
// operation itself is builtin.
pub fn compound_on_index_mut(v: &mut Vec3, i: usize) -> u32 {
    v[i] += 10;
    v[i]
}
