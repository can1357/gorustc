async fn a() -> i32 { 1 }
async fn b(x: i32, (y, z): (i32, i32)) -> i32 {
    a().await + x + y + z
}
async fn c(_: i32, mut m: i32) { m += 1; }
