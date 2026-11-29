fn helper() -> u32 {
    #[test]
    fn inside_fn() {}
    7
}

pub fn value() -> u32 { helper() }

#[test]
fn top() { assert_eq!(value(), 7); }

fn main() { println!("{}", value()); }
