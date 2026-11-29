#![feature(coroutines, stmt_expr_attributes, coroutine_trait)]
fn f() {
    let c = #[coroutine] || {
        yield 1;
        yield 2;
        3
    };
    let d = #[coroutine] static || { yield; };
}
