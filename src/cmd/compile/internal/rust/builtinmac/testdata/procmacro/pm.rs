// edition:2021
// rustc-flags: --crate-type proc-macro
extern crate proc_macro;
use proc_macro::TokenStream;

#[proc_macro]
pub fn bang(input: TokenStream) -> TokenStream { input }

#[proc_macro_derive(MyDerive, attributes(helper))]
pub fn derive(input: TokenStream) -> TokenStream { let _ = input; TokenStream::new() }

#[proc_macro_attribute]
pub fn attr(_a: TokenStream, item: TokenStream) -> TokenStream { item }

fn private_helper() {}

#[proc_macro_derive(Other)]
pub fn other(input: TokenStream) -> TokenStream { input }
