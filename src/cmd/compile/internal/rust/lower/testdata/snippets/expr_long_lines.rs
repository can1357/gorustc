fn function_with_a_very_long_name(first_argument: i32, second_argument: i32, third_argument: i32) -> i32 { first_argument }
fn f() -> i32 {
    let result = function_with_a_very_long_name(1111111111, 2222222222, 3333333333) + function_with_a_very_long_name(4, 5, 6);
    let tuple = (result, result, result, result, result, result, result, result, result, result, result);
    result
}
