fn main() {
    macro_rules! local { () => { struct InBlock; } }
    local!();
    let _ = InBlock;
    {
        macro_rules! local { () => { struct Shadowed; } }
        local!();
        let _ = Shadowed;
    }
    println!("CHECK_X={}", std::any::type_name::<X>());
}
struct X;
