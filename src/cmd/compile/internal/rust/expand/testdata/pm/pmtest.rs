// Test proc macros for package expand. Each macro reports the tokens it
// received through a deterministic token-by-token rendering, so that the
// expansion can be compared between rustc and gorustc.
extern crate proc_macro;
use proc_macro::{Delimiter, TokenStream, TokenTree};

fn render(ts: TokenStream, out: &mut String) {
    for tt in ts {
        match tt {
            TokenTree::Group(g) => {
                let (o, c) = match g.delimiter() {
                    Delimiter::Parenthesis => ("(", ")"),
                    Delimiter::Brace => ("{", "}"),
                    Delimiter::Bracket => ("[", "]"),
                    Delimiter::None => ("<<", ">>"),
                };
                out.push_str(o);
                out.push(' ');
                render(g.stream(), out);
                out.push_str(c);
                out.push(' ');
            }
            other => {
                out.push_str(&other.to_string());
                out.push(' ');
            }
        }
    }
}

fn rendered(ts: TokenStream) -> String {
    let mut s = String::new();
    render(ts, &mut s);
    s
}

fn str_lit(s: &str) -> String {
    format!("{:?}", s)
}

fn type_name(ts: TokenStream) -> String {
    let mut next = false;
    for tt in ts {
        if let TokenTree::Ident(i) = &tt {
            let s = i.to_string();
            if next {
                return s;
            }
            if s == "struct" || s == "enum" || s == "union" {
                next = true;
            }
        }
    }
    "Unknown".to_string()
}

/// Reports its input as `const SHOW_<Name>: &str = "...";`.
#[proc_macro_derive(ShowInput, attributes(helper))]
pub fn show_input(input: TokenStream) -> TokenStream {
    let name = type_name(input.clone());
    format!("const SHOW_{}: &str = {};", name, str_lit(&rendered(input))).parse().unwrap()
}

/// `#[record(NAME)] item` keeps the item and adds
/// `const NAME: &str = "<attr> | <item>";`.
#[proc_macro_attribute]
pub fn record(attr: TokenStream, item: TokenStream) -> TokenStream {
    let name = attr.to_string();
    let report = format!("{} | {}", rendered(attr), rendered(item.clone()));
    let mut out = item;
    out.extend(format!("const {}: &str = {};", name.trim(), str_lit(&report)).parse::<TokenStream>().unwrap());
    out
}

/// `#[replace] item` replaces the item by `fn replaced() {}`.
#[proc_macro_attribute]
pub fn replace(_attr: TokenStream, _item: TokenStream) -> TokenStream {
    "fn replaced() {}".parse().unwrap()
}

/// `make!(tokens)` expands to its input.
#[proc_macro]
pub fn make(input: TokenStream) -> TokenStream {
    input
}

/// `#[respan_attr] item` emits `#[record(RESPANNED)] item` where the `#`
/// carries the span of the item's last token, so the new attribute's
/// tokens are out of source order (as macros that re-emit input tokens
/// produce).
#[proc_macro_attribute]
pub fn respan_attr(_attr: TokenStream, item: TokenStream) -> TokenStream {
    use proc_macro::{Group, Ident, Punct, Spacing, Span};
    let mut last = Span::call_site();
    for tt in item.clone() {
        last = tt.span();
    }
    let mut pound = Punct::new('#', Spacing::Alone);
    pound.set_span(last);
    let inner: TokenStream = vec![
        TokenTree::Ident(Ident::new("record", Span::call_site())),
        TokenTree::Group(Group::new(Delimiter::Parenthesis, "RESPANNED".parse().unwrap())),
    ]
    .into_iter()
    .collect();
    let mut out: TokenStream = vec![TokenTree::Punct(pound), TokenTree::Group(Group::new(Delimiter::Bracket, inner))]
        .into_iter()
        .collect();
    out.extend(item);
    out
}

static SEEN: std::sync::Mutex<Vec<String>> = std::sync::Mutex::new(Vec::new());

/// `#[remember] item` records the item's name in process-global state.
#[proc_macro_attribute]
pub fn remember(_attr: TokenStream, item: TokenStream) -> TokenStream {
    let name = type_name(item.clone());
    SEEN.lock().unwrap().push(name);
    item
}

/// `recall!()` expands to a string of the names remembered so far in this
/// process (napi-derive style state shared between invocations).
#[proc_macro]
pub fn recall(_input: TokenStream) -> TokenStream {
    let seen = SEEN.lock().unwrap().join(",");
    str_lit(&seen).parse().unwrap()
}
