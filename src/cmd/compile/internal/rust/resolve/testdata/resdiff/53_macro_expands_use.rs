mod a { pub struct ViaMacroUse; }
macro_rules! import { ($p:path) => { use $p as CHECK_M; } }
import!(a::ViaMacroUse);
fn main() {
    println!("CHECK_M={}", std::any::type_name::<CHECK_M>());
}
