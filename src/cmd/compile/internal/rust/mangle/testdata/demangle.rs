// Demangling helper for the mangle tests: reads one symbol per line and
// prints `symbol<TAB>demangled<TAB>alternate` ("!" when the symbol is not a
// Rust symbol rustc-demangle accepts).
use std::io::BufRead;

fn main() {
    let stdin = std::io::stdin();
    for line in stdin.lock().lines() {
        let line = line.unwrap();
        match rustc_demangle::try_demangle(&line) {
            Ok(d) => println!("{}\t{}\t{:#}", line, d, d),
            Err(_) => println!("{}\t!\t!", line),
        }
    }
}
