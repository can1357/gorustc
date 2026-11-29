// Probe: which uses of stab_lib are unstable (one use per line, tagged).
#![allow(unused)]
extern crate stab_lib;
fn main() {
    stab_lib::umod::inner(); // probe: umod::inner
    let s = stab_lib::smod::St { field: 1 }; // probe: smod::St
    let e = stab_lib::smod::En::V1; // probe: smod::En::V1
    let e2 = stab_lib::smod::En::V2; // probe: smod::En::V2
    stab_lib::smod::implied(); // probe: smod::implied
    let v = stab_lib::smod::cfn(); // probe: smod::cfn
    let u = stab_lib::smod::UStruct { g: 1 }; // probe: smod::UStruct
}
