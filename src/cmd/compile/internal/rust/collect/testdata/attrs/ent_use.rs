// Probe: `main` imported into the crate root.
mod m { pub fn main() { println!("imported main"); } }
use m::main;
