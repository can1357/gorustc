use std::collections::HashMap as CHECK_HM;
use std::fmt::Write as CHECK_W;
use core::cmp::Ordering as CHECK_O;
use alloc_alias::string::String as CHECK_S;
extern crate alloc as alloc_alias;
fn main() {
    println!("CHECK_HM={}", std::any::type_name::<CHECK_HM<u8,u8>>());
    println!("CHECK_O={}", std::any::type_name::<CHECK_O>());
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
    println!("CHECK_W={}", std::any::type_name::<dyn CHECK_W>());
}
