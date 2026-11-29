// Locals with destructors live across suspension points, and `?`.
#![crate_type = "lib"]

pub struct D(pub u32);
impl Drop for D {
    fn drop(&mut self) {}
}

pub async fn noop() {}

// A Drop local live across an await: drop shim and poisoning on unwind.
pub async fn holds_drop() -> u32 {
    let d = D(1);
    noop().await;
    d.0
}

// A by-value Drop argument saved in the state.
pub async fn drop_arg(d: D) -> u32 {
    noop().await;
    d.0
}

pub struct E;

pub async fn res() -> Result<u32, E> { Ok(1) }

// `?` inside async.
pub async fn question() -> Result<u32, E> {
    let v = res().await?;
    Ok(v + 1)
}
