fn f(v: &mut Vec<i32>, i: usize) {
    v[i] += 1;
    v[i + 1] *= v[i];
}
