// Proc macros exercised by the integration tests. Built with
// `rustc --crate-type proc-macro` by the test driver.
#![feature(proc_macro_def_site, proc_macro_span)]

extern crate proc_macro;

use proc_macro::{Delimiter, Group, Ident, Literal, Punct, Spacing, Span, TokenStream, TokenTree};

/// Emits `impl<generics> Describe for Name<args> { fn describe() -> &'static str { "Name: f1, f2" } }`.
#[proc_macro_derive(Describe, attributes(describe))]
pub fn derive_describe(input: TokenStream) -> TokenStream {
    let mut it = input.into_iter().peekable();
    let mut name = String::new();
    // Skip attributes and visibility up to `struct`.
    while let Some(tt) = it.next() {
        if let TokenTree::Ident(i) = &tt {
            if i.to_string() == "struct" {
                if let Some(TokenTree::Ident(n)) = it.next() {
                    name = n.to_string();
                }
                break;
            }
        }
    }
    // Generics.
    let mut params = String::new();
    let mut args: Vec<String> = Vec::new();
    if let Some(TokenTree::Punct(p)) = it.peek() {
        if p.as_char() == '<' {
            it.next();
            let mut depth = 1;
            let mut at_param_start = true;
            let mut lifetime = false;
            let mut is_const = false;
            while let Some(tt) = it.next() {
                match &tt {
                    TokenTree::Punct(p) if p.as_char() == '<' => depth += 1,
                    TokenTree::Punct(p) if p.as_char() == '>' => {
                        depth -= 1;
                        if depth == 0 {
                            break;
                        }
                    }
                    TokenTree::Punct(p) if p.as_char() == ',' && depth == 1 => {
                        at_param_start = true;
                        params.push_str(", ");
                        continue;
                    }
                    TokenTree::Punct(p) if p.as_char() == '\'' && at_param_start => {
                        lifetime = true;
                    }
                    TokenTree::Ident(i) if at_param_start && i.to_string() == "const" => {
                        is_const = true;
                    }
                    TokenTree::Ident(i) if at_param_start => {
                        args.push(if lifetime { format!("'{}", i) } else { i.to_string() });
                        at_param_start = false;
                        lifetime = false;
                        let _ = is_const;
                        is_const = false;
                    }
                    _ => {}
                }
                params.push_str(&tt.to_string());
                if let TokenTree::Punct(p) = &tt {
                    if p.spacing() == Spacing::Alone {
                        params.push(' ');
                    }
                } else {
                    params.push(' ');
                }
            }
        }
    }
    // Fields: the last brace group.
    let mut fields = Vec::new();
    for tt in it {
        if let TokenTree::Group(g) = tt {
            if g.delimiter() == Delimiter::Brace {
                let mut prev: Option<String> = None;
                let mut depth = 0i32;
                for t in g.stream() {
                    match &t {
                        TokenTree::Punct(p) if p.as_char() == '<' => depth += 1,
                        TokenTree::Punct(p) if p.as_char() == '>' => depth -= 1,
                        TokenTree::Punct(p) if p.as_char() == ':' && depth == 0 && p.spacing() == Spacing::Alone => {
                            if let Some(n) = prev.take() {
                                fields.push(n);
                            }
                        }
                        _ => {}
                    }
                    prev = if let TokenTree::Ident(i) = &t { Some(i.to_string()) } else { None };
                }
            }
        }
    }
    let src = format!(
        "impl<{params}> Describe for {name}<{args}> {{ fn describe() -> &'static str {{ \"{name}: {fields}\" }} }}",
        args = args.join(", "),
        fields = fields.join(", "),
    );
    src.parse().unwrap()
}

/// Wraps the function body: `fn f() { BODY }` becomes
/// `fn f() { let __tag = "TAG"; let __r = BODY; __r }`.
#[proc_macro_attribute]
pub fn wrap(attr: TokenStream, item: TokenStream) -> TokenStream {
    let tag = attr.to_string();
    let mut trees: Vec<TokenTree> = item.into_iter().collect();
    let body = match trees.pop() {
        Some(TokenTree::Group(g)) if g.delimiter() == Delimiter::Brace => g,
        _ => panic!("wrap expects a function"),
    };
    let mut inner: TokenStream = format!("let __tag = {:?}; let __r = ", tag).parse().unwrap();
    inner.extend([TokenTree::Group(body)]);
    inner.extend("; __r".parse::<TokenStream>().unwrap());
    let mut out: TokenStream = trees.into_iter().collect();
    out.extend([TokenTree::Group(Group::new(Delimiter::Brace, inner))]);
    out
}

/// Attribute macro returning the item unchanged.
#[proc_macro_attribute]
pub fn identity_attr(_attr: TokenStream, item: TokenStream) -> TokenStream {
    item
}

/// Returns its input unchanged.
#[proc_macro]
pub fn identity(input: TokenStream) -> TokenStream {
    input
}

/// Returns its input rebuilt tree by tree (exercises the stream builders).
#[proc_macro]
pub fn rebuild(input: TokenStream) -> TokenStream {
    fn go(s: TokenStream) -> TokenStream {
        s.into_iter()
            .map(|tt| match tt {
                TokenTree::Group(g) => {
                    let mut n = Group::new(g.delimiter(), go(g.stream()));
                    n.set_span(g.span());
                    TokenTree::Group(n)
                }
                other => other,
            })
            .collect()
    }
    go(input)
}

/// Reverses the top-level token trees.
#[proc_macro]
pub fn reverse(input: TokenStream) -> TokenStream {
    let mut v: Vec<TokenTree> = input.into_iter().collect();
    v.reverse();
    v.into_iter().collect()
}

/// Emits idents with call-site, mixed-site and def-site spans, then spans
/// derived from the first and last input tokens.
#[proc_macro]
pub fn spans(input: TokenStream) -> TokenStream {
    let toks: Vec<TokenTree> = input.into_iter().collect();
    let first = toks.first().map(|t| t.span()).unwrap_or_else(Span::call_site);
    let last = toks.last().map(|t| t.span()).unwrap_or_else(Span::call_site);
    let lit_sub = toks.iter().find_map(|t| match t {
        TokenTree::Literal(l) => l.subspan(1..3),
        _ => None,
    });
    let mut out = vec![
        TokenTree::Ident(Ident::new("call", Span::call_site())),
        TokenTree::Ident(Ident::new("mixed", Span::mixed_site())),
        TokenTree::Ident(Ident::new("def", Span::def_site())),
        TokenTree::Ident(Ident::new("joined", first.join(last).unwrap_or(Span::call_site()))),
        TokenTree::Ident(Ident::new("resolved", first.resolved_at(Span::mixed_site()))),
        TokenTree::Ident(Ident::new("located", first.located_at(Span::call_site()))),
        TokenTree::Ident(Ident::new("start", first.start())),
        TokenTree::Ident(Ident::new("end", last.end())),
        TokenTree::Ident(Ident::new("callstart", Span::call_site().start())),
        TokenTree::Ident(Ident::new("callend", Span::call_site().end())),
        TokenTree::Ident(Ident::new("source", first.source())),
    ];
    if let Some(s) = lit_sub {
        out.push(TokenTree::Ident(Ident::new("sub", s)));
    }
    let mut p = Punct::new('+', Spacing::Joint);
    p.set_span(Span::mixed_site());
    out.push(TokenTree::Punct(p));
    out.push(TokenTree::Punct(Punct::new('=', Spacing::Alone)));
    let mut l = Literal::u8_suffixed(7);
    l.set_span(Span::def_site());
    out.push(TokenTree::Literal(l));
    out.push(TokenTree::Literal(Literal::i32_unsuffixed(-5)));
    out.into_iter().collect()
}

/// Joins the first two input tokens' spans (`None` -> `nojoin`).
#[proc_macro]
pub fn join2(input: TokenStream) -> TokenStream {
    let toks: Vec<TokenTree> = input.into_iter().collect();
    match toks[0].span().join(toks[1].span()) {
        Some(s) => TokenTree::Ident(Ident::new("joined", s)).into(),
        None => TokenTree::Ident(Ident::new("nojoin", Span::call_site())).into(),
    }
}

/// Reports the environment and span location information as string literals.
#[proc_macro]
pub fn env_info(input: TokenStream) -> TokenStream {
    let first = input.into_iter().next().map(|t| t.span()).unwrap_or_else(Span::call_site);
    let cs = Span::call_site();
    let vals = [
        format!("var={}", std::env::var("PM_TEST_VAR").unwrap_or_else(|_| "<unset>".into())),
        format!("cwd={}", std::env::current_dir().unwrap().display()),
        format!("file={}", cs.file()),
        format!("local={:?}", cs.local_file()),
        format!("line={}", cs.line()),
        format!("col={}", cs.column()),
        format!("firstline={}", first.line()),
        format!("firstcol={}", first.column()),
        format!("src={:?}", first.source_text()),
        format!("bytes={:?}", first.byte_range()),
    ];
    vals.iter().map(|v| TokenTree::Literal(Literal::string(v))).collect()
}

/// Panics with a message.
#[proc_macro]
pub fn boom(_input: TokenStream) -> TokenStream {
    panic!("boom: the macro exploded")
}

/// Sleeps for the number of milliseconds given as its input.
#[proc_macro]
pub fn slow(input: TokenStream) -> TokenStream {
    let ms: u64 = input.to_string().trim().parse().unwrap();
    std::thread::sleep(std::time::Duration::from_millis(ms));
    TokenStream::new()
}

/// Prints to stdout and stderr, then returns `printed`.
#[proc_macro]
pub fn noisy(_input: TokenStream) -> TokenStream {
    println!("hello from a noisy macro");
    eprintln!("noisy macro stderr");
    TokenTree::Ident(Ident::new("printed", Span::call_site())).into()
}

/// Returns `to_string()` of its input as a string literal.
#[proc_macro]
pub fn stringify_pm(input: TokenStream) -> TokenStream {
    TokenTree::Literal(Literal::string(&input.to_string())).into()
}

/// Describes the token trees it receives (kind, text, jointness) as one
/// string literal, so the view a macro gets can be compared with rustc's.
#[proc_macro]
pub fn show(input: TokenStream) -> TokenStream {
    fn go(s: TokenStream, out: &mut Vec<String>) {
        for t in s {
            match t {
                TokenTree::Group(g) => {
                    out.push(format!("G{:?}(", g.delimiter()));
                    go(g.stream(), out);
                    out.push(")".into());
                }
                TokenTree::Punct(p) => out.push(format!(
                    "P{}{}",
                    p.as_char(),
                    if p.spacing() == Spacing::Joint { "j" } else { "a" }
                )),
                TokenTree::Ident(i) => out.push(format!("I{}", i)),
                TokenTree::Literal(l) => out.push(format!("L{}", l)),
            }
        }
    }
    let mut v = Vec::new();
    go(input, &mut v);
    TokenTree::Literal(Literal::string(&v.join(" "))).into()
}

static RECORDED: std::sync::Mutex<Vec<String>> = std::sync::Mutex::new(Vec::new());

/// Records the attribute's argument in process-global state.
#[proc_macro_attribute]
pub fn record(attr: TokenStream, item: TokenStream) -> TokenStream {
    RECORDED.lock().unwrap().push(attr.to_string());
    item
}

/// Fails unless the attribute's argument was recorded earlier in this
/// process.
#[proc_macro_attribute]
pub fn require(attr: TokenStream, item: TokenStream) -> TokenStream {
    let name = attr.to_string();
    if !RECORDED.lock().unwrap().contains(&name) {
        panic!("`{}` was not recorded", name);
    }
    item
}

/// Returns the recorded names, comma separated, as a string literal.
#[proc_macro]
pub fn recorded(_input: TokenStream) -> TokenStream {
    TokenTree::Literal(Literal::string(&RECORDED.lock().unwrap().join(","))).into()
}

/// Aborts the server process.
#[proc_macro]
pub fn abort_process(_input: TokenStream) -> TokenStream {
    std::process::abort()
}

static REGISTER_INDEX: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);

/// napi-like: returns the item unchanged followed by
/// `const __REG_<fn name>_<n>: usize = <n>;`, n counting the invocations
/// in this process.
#[proc_macro_attribute]
pub fn register(_attr: TokenStream, item: TokenStream) -> TokenStream {
    let n = REGISTER_INDEX.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    let mut name = String::new();
    let mut it = item.clone().into_iter();
    while let Some(tt) = it.next() {
        if let TokenTree::Ident(i) = &tt {
            if i.to_string() == "fn" {
                if let Some(TokenTree::Ident(n)) = it.next() {
                    name = n.to_string();
                }
                break;
            }
        }
    }
    let mut out = item;
    out.extend(format!("const __REG_{}_{}: usize = {};", name, n, n).parse::<TokenStream>().unwrap());
    out
}

/// Returns a value that differs on every run (not deterministic).
#[proc_macro]
pub fn entropy(_input: TokenStream) -> TokenStream {
    let t = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos();
    TokenTree::Literal(Literal::u128_unsuffixed(t)).into()
}
