macro_rules! gen { ($($n:ident),*) => { $(pub struct $n;)* } }
gen!(One, Two);
macro_rules! pick { (one) => { One }; (two) => { Two } }
type Picked = pick!(two);
use self::Picked as CHECK_P;
fn main() {
    println!("CHECK_P={}", std::any::type_name::<CHECK_P>());
}
