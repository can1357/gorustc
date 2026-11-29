// Probe: `main` imported through a nested use tree.
mod m { pub fn main() { println!("nested main"); } pub fn other() {} }
use m::{other, main};
