// Overloaded operators: user Add/Sub/Neg/Not/AddAssign/PartialEq/
// PartialOrd impls, by-ref comparison autoref, operators on references,
// mixed Rhs types, inference of the Rhs from impls.
pub struct V(i32, i32);

impl Clone for V {
    fn clone(&self) -> V {
        *self
    }
}
impl Copy for V {}

impl Add for V {
    type Output = V;
    fn add(self, o: V) -> V {
        V(self.0 + o.0, self.1 + o.1)
    }
}

impl Add<i32> for V {
    type Output = V;
    fn add(self, o: i32) -> V {
        V(self.0 + o, self.1 + o)
    }
}

impl<'a> Sub<&'a V> for &'a V {
    type Output = V;
    fn sub(self, o: &V) -> V {
        V(self.0 - o.0, self.1 - o.1)
    }
}

impl Neg for V {
    type Output = V;
    fn neg(self) -> V {
        V(-self.0, -self.1)
    }
}

impl Not for V {
    type Output = bool;
    fn not(self) -> bool {
        self.0 == 0 && self.1 == 0
    }
}

impl AddAssign<i32> for V {
    fn add_assign(&mut self, o: i32) {
        self.0 += o;
        self.1 += o;
    }
}

impl PartialEq for V {
    fn eq(&self, o: &V) -> bool {
        self.0 == o.0 && self.1 == o.1
    }
}

impl PartialOrd for V {
    fn lt(&self, o: &V) -> bool {
        self.0 < o.0
    }
    fn le(&self, o: &V) -> bool {
        self.0 <= o.0
    }
    fn gt(&self, o: &V) -> bool {
        self.0 > o.0
    }
    fn ge(&self, o: &V) -> bool {
        self.0 >= o.0
    }
}

pub fn add_values(a: V, b: V) -> V {
    a + b + 1
}

pub fn sub_refs(a: &V, b: &V) -> V {
    a - b
}

pub fn unary(a: V) -> (V, bool) {
    (-a, !a)
}

pub fn compound(mut a: V) -> V {
    a += 3;
    a
}

pub fn comparisons(a: V, b: V) -> bool {
    a == b || a < b || a >= b
}

pub fn compare_refs(a: &V, b: &V) -> bool {
    *a != *b
}

pub fn infer_rhs(a: V) -> V {
    let k = 2;
    a + k
}
