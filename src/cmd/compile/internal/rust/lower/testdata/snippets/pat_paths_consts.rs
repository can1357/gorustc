const LIMIT: i32 = 10;
struct Unit;
enum Color { Red, Green, Blue }
fn f(x: i32, c: Color, u: Unit) -> i32 {
    let Unit = u;
    let a = match x { LIMIT => 1, i32::MAX => 2, _ => 0 };
    let b = match c { Color::Red => 1, Color::Green | Color::Blue => 2 };
    a + b
}
