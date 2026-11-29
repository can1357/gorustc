macro_rules! make_test {
    ($name:ident, $e:expr) => {
        #[test]
        fn $name() { assert!($e); }
    };
}

make_test!(generated_one, 1 < 2);
make_test!(generated_two, true);

#[cfg(test)]
mod tests {
    #[test]
    fn plain() {}
    #[cfg(not(test))]
    #[test]
    fn never() {}
}
