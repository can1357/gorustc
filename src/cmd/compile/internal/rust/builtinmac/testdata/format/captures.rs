pub fn captures(a: i32, width: usize, prec: usize, s: &str, _x: u8, été: u8) {
    let _ = format_args!("{a}");
    let _ = format_args!("{a} {a}");
    let _ = format_args!("{a:?} {s:>10}");
    let _ = format_args!("{a} {}", s);
    let _ = format_args!("{} {a} {}", 1, 2);
    let _ = format_args!("{a:width$}");
    let _ = format_args!("{a:.prec$}");
    let _ = format_args!("{a:width$.prec$}");
    let _ = format_args!("{s:>width$.prec$} {a}");
    let _ = format_args!("{0:width$}", a);
    let _ = format_args!("{:width$.prec$}", a);
    let _ = format_args!("{a} {b}", b = 2);
    let _ = format_args!("{b} {a}", b = 2);
    let _ = format_args!("{_x}");
    let _ = format_args!("{été}");
    let _ = format_args!("{a:#x}{a:#o}");
}
