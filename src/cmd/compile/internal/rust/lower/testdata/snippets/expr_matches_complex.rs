enum Shape { Circle { r: f64 }, Rect { w: f64, h: f64 }, Tri(f64, f64, f64) }
fn area(s: &Shape) -> f64 {
    match s {
        Shape::Circle { r } => 3.14 * r * r,
        &Shape::Rect { w, h } if w > 0.0 => w * h,
        Shape::Rect { .. } => 0.0,
        Shape::Tri(a, b, c) => { let p = (a + b + c) / 2.0; p }
    }
}
