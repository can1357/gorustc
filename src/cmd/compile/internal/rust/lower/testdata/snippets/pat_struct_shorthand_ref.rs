struct P { x: i32, y: String }
fn f(p: &P) -> usize {
    let P { x, ref y } = *p;
    let &P { x: ref xx, .. } = p;
    y.len() + *xx as usize + x as usize
}
