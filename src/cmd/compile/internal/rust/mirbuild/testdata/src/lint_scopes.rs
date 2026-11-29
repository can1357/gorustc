// golden: is_some f
// scopes: is_some f
pub fn is_some(x: &Option<u8>) -> bool {
    matches!(*x, Some(_))
}

pub fn f(#[allow(unused_variables)] a: u8, b: u8) -> u8 {
    #[allow(unused_variables)]
    let c = a;
    let d = {
        #[deny(unused)]
        let e = b;
        e
    };
    #[warn(dead_code)]
    match d {
        0 => 1,
        _ => {
            #[allow(unused)]
            {
                2
            }
        }
    }
}
