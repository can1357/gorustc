// Differential C/Rust ABI test input: the LLVM signature rustc emits for
// each function (testdata/abi.expected) is compared with the FnAbi the Go
// test computes for the same signature.
#![allow(dead_code, improper_ctypes_definitions, unused_variables)]
#![feature(rust_cold_cc)]

#[repr(C)] pub struct SA { a: u8, b: u32 }
#[repr(C)] pub struct SB { a: f64, b: u32 }
#[repr(C)] pub struct SF3 { a: f32, b: f32, c: f32 }
#[repr(C)] pub struct SF2 { a: f32, b: f32 }
#[repr(C)] pub struct SD2 { a: f64, b: f64 }
#[repr(C)] pub struct SD3 { a: f64, b: f64, c: f64 }
#[repr(C)] pub struct SU3 { a: u64, b: u64, c: u64 }
#[repr(C)] pub struct SB3 { a: [u8; 3] }
#[repr(C)] pub struct S128 { a: u128 }
#[repr(C)] pub struct SI { a: i8, b: i16 }
#[repr(C)] pub union UFU { a: f32, b: u32 }
#[repr(C)] pub union UDU { a: f64, b: u64 }
#[repr(C)] pub union UMix { a: f32, b: (u8, u8, u8, u8, u8, u8) }
#[repr(C)] pub struct SFU { a: f32, b: u64 }
#[repr(C)] pub struct SV4 { a: [f32; 4] }
#[repr(C)] pub struct SMix { a: u16, b: f32, c: u8 }
#[repr(C)] pub struct SBool { a: bool }
#[repr(C)] pub struct SChar { a: char }
#[repr(C)] pub struct SUD { a: u64, b: f64 }
#[repr(C)] pub struct SB9 { a: [u8; 9] }
#[repr(C)] pub struct SU5 { a: [u32; 5] }
#[repr(C)] pub struct SZ;
#[repr(transparent)] pub struct TD(f64);
#[repr(transparent)] pub struct TS(SD2);
#[repr(C)] pub struct SNest { a: SF2, b: f32 }
#[repr(C, packed)] pub struct SPk { a: u8, b: u32 }
#[repr(C, align(16))] pub struct SAl { a: u8 }
#[repr(C, align(32))] pub struct SAl32 { a: u64 }
#[repr(C)] pub struct SF1 { a: f32 }
#[repr(C)] pub struct SDF { a: f64, b: f32 }
#[repr(C)] pub struct SFD { a: f32, b: f64 }
#[repr(C)] pub struct SArr { a: [f64; 2] }
#[repr(C)] pub struct SPtr { a: *const u8, b: u32 }
#[repr(u8)] pub enum E8 { A, B }
#[repr(C)] pub enum EC { A, B = 7 }
#[repr(i16)] pub enum EI { A = -3, B }
#[repr(C)] pub struct SWithE { a: E8, b: f32 }
#[repr(C)] pub struct S2I { a: i32, b: i32 }
#[repr(C)] pub struct S3I { a: i32, b: i32, c: i32 }
#[repr(C)] pub struct S4H { a: u16, b: u16, c: u16, d: u16, e: u16 }
#[repr(C)] pub struct SI128F { a: i128, b: u8 }
#[unsafe(no_mangle)] pub extern "C" fn f001(a0: SA) -> SA { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f002(a0: SB) -> SB { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f003(a0: SF3) -> SF3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f004(a0: SF2) -> SF2 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f005(a0: SD2) -> SD2 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f006(a0: SD3) -> SD3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f007(a0: SU3) -> SU3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f008(a0: SB3) -> SB3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f009(a0: S128) -> S128 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f010(a0: SI) -> SI { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f011(a0: UFU) -> UFU { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f012(a0: UDU) -> UDU { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f013(a0: UMix) -> UMix { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f014(a0: SFU) -> SFU { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f015(a0: SV4) -> SV4 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f016(a0: SMix) -> SMix { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f017(a0: SBool) -> SBool { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f018(a0: SChar) -> SChar { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f019(a0: SUD) -> SUD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f020(a0: SB9) -> SB9 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f021(a0: SU5) -> SU5 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f022(a0: SZ) -> SZ { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f023(a0: TD) -> TD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f024(a0: TS) -> TS { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f025(a0: SNest) -> SNest { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f026(a0: SPk) -> SPk { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f027(a0: SAl) -> SAl { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f028(a0: SAl32) -> SAl32 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f029(a0: SF1) -> SF1 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f030(a0: SDF) -> SDF { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f031(a0: SFD) -> SFD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f032(a0: SArr) -> SArr { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f033(a0: SPtr) -> SPtr { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f034(a0: E8) -> E8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f035(a0: EC) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f036(a0: EI) -> EI { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f037(a0: SWithE) -> SWithE { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f038(a0: S2I) -> S2I { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f039(a0: S3I) -> S3I { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f040(a0: S4H) -> S4H { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f041(a0: SI128F) -> SI128F { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f042(a0: u8, a1: u8) -> u8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f043(a0: i8, a1: i8) -> i8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f044(a0: bool, a1: bool) -> bool { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f045(a0: u16, a1: u16) -> u16 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f046(a0: i16, a1: i16) -> i16 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f047(a0: u32, a1: u32) -> u32 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f048(a0: i32, a1: i32) -> i32 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f049(a0: u64, a1: u64) -> u64 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f050(a0: i64, a1: i64) -> i64 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f051(a0: usize, a1: usize) -> usize { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f052(a0: f32, a1: f32) -> f32 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f053(a0: f64, a1: f64) -> f64 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f054(a0: u128, a1: u128) -> u128 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f055(a0: i128, a1: i128) -> i128 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f056(a0: char, a1: char) -> char { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f057(a0: *const u8, a1: *const u8) -> *const u8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f058(a0: &'static u8, a1: &'static u8) -> &'static u8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f059(a0: (), a1: ()) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f060(a0: E8, a1: E8) -> E8 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f061(a0: EC, a1: EC) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f062(a0: EI, a1: EI) -> EI { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f063(a0: Option<&'static u8>, a1: Option<&'static u8>) -> Option<&'static u8> { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f064(a0: SF1, a1: SU5, a2: i32) -> usize { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f065(a0: SNest, a1: UDU) -> u64 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f066(a0: i16, a1: f64, a2: E8, a3: SArr) -> i64 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f067(a0: SB3, a1: SPtr) -> u64 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f068(a0: SU3, a1: SChar) -> SChar { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f069(a0: UFU) -> UDU { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f070(a0: SU3) -> u32 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f071(a0: SMix, a1: SArr, a2: E8) -> SU3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f072(a0: S128, a1: SNest, a2: SB, a3: i128, a4: UDU) -> UFU { loop {} }
#[unsafe(no_mangle)] pub extern "C-unwind" fn f073(a0: SPk, a1: u128, a2: SB3, a3: SF1) -> i64 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f074(a0: SBool) -> SD2 { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f075(a0: SPtr, a1: SWithE, a2: SUD, a3: S2I, a4: UDU, a5: SWithE, a6: SNest, a7: SBool, a8: SI) -> S3I { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f076(a0: f32, a1: UFU, a2: SBool, a3: SD2) -> SA { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f077(a0: SV4, a1: SV4, a2: usize, a3: *const u8, a4: SF3, a5: SArr, a6: Option<&'static u8>, a7: E8) -> SZ { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f078(a0: SArr, a1: u32, a2: TD, a3: usize, a4: EC, a5: S128, a6: UFU, a7: S3I) -> SUD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f079(a0: SFU, a1: SA, a2: UDU, a3: S4H, a4: SWithE, a5: i64) -> f64 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f080(a0: SAl, a1: TD, a2: i64, a3: u64, a4: SFD, a5: SAl, a6: SChar, a7: SB9) -> UFU { loop {} }
#[unsafe(no_mangle)] pub extern "C-unwind" fn f081(a0: SV4, a1: SF1, a2: SAl32, a3: TD, a4: TD, a5: bool, a6: S2I, a7: TS) -> Option<&'static u8> { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f082(a0: SA, a1: u64) -> SD3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f083(a0: SArr, a1: SI, a2: SF1) -> SF1 { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f084(a0: Option<&'static u8>, a1: EI) -> SDF { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f085(a0: (), a1: E8, a2: SB3, a3: SFU, a4: SAl32) -> SArr { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f086(a0: SB3, a1: EC, a2: f32, a3: SA, a4: EC, a5: SB3, a6: SZ) -> SB3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f087(a0: UMix, a1: SB, a2: UDU, a3: SV4, a4: u8, a5: E8, a6: SArr, a7: SD3) -> SPk { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f088(a0: &'static u8, a1: SPk, a2: SF3, a3: SBool, a4: SU5, a5: TS) -> SArr { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f089(a0: SWithE, a1: SNest, a2: S4H, a3: S128, a4: SF1, a5: SF1, a6: SDF, a7: SF1) -> i128 { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f090(a0: u64, a1: SF3, a2: i64, a3: SD2, a4: EC, a5: EI, a6: char) -> SZ { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f091(a0: i128) -> u8 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f092(a0: SD3, a1: u128, a2: SNest) -> SMix { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f093(a0: SD2, a1: SMix) -> SAl { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f094(a0: TD, a1: SV4, a2: SNest, a3: S3I, a4: *const u8) -> char { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f095(a0: S4H, a1: S4H, a2: SChar, a3: f32, a4: E8, a5: i128, a6: SPtr, a7: SZ) -> SArr { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f096(a0: SPk, a1: EI, a2: SF2, a3: bool, a4: SD2, a5: SD2, a6: SNest, a7: E8) -> SPk { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f097(a0: EC) -> SD2 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f098(a0: SAl, a1: UDU) -> SF2 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f099(a0: TS, a1: EI, a2: SU3) -> SD3 { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f100(a0: SU5, a1: SUD, a2: SU3, a3: SMix, a4: SI128F, a5: S2I, a6: EC, a7: SF3, a8: SI128F) -> S128 { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f101(a0: SF2, a1: SF2, a2: SA, a3: TS) -> SFD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f102(a0: S3I) -> SFU { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f103(a0: SF3, a1: SPk, a2: SV4, a3: TD, a4: EI) -> SI128F { loop {} }
#[unsafe(no_mangle)] pub extern "C-unwind" fn f104(a0: SNest, a1: f32, a2: SU3, a3: i128, a4: SB3, a5: S3I) -> SF2 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f105(a0: S4H, a1: SBool, a2: SMix, a3: u8) -> S4H { loop {} }
#[unsafe(no_mangle)] pub extern "C-unwind" fn f106(a0: S4H, a1: SB9, a2: f32, a3: SZ, a4: *const u8, a5: SAl32) -> S2I { loop {} }
#[unsafe(no_mangle)] pub extern "C-unwind" fn f107(a0: S4H, a1: SA, a2: E8, a3: S3I) -> SUD { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f108(a0: S4H, a1: SDF) -> SF1 { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f109(a0: SPtr, a1: f32, a2: SDF, a3: EI, a4: Option<&'static u8>, a5: &'static u8, a6: u16) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f110(a0: SI128F, a1: SU5, a2: E8, a3: SMix, a4: SFU, a5: S3I, a6: SZ, a7: TD) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f111(a0: &'static u8, a1: bool, a2: i8, a3: S4H, a4: SDF, a5: SU5, a6: i128, a7: SD2, a8: SPtr) { loop {} }
#[unsafe(no_mangle)] pub extern "system" fn f112(a0: SD3, a1: u16, a2: UFU, a3: SD3) -> SMix { loop {} }
#[unsafe(no_mangle)] pub extern "sysv64" fn f113(a0: EC, a1: UMix, a2: SB9, a3: UDU) -> SU3 { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f114(a0: u64, a1: u64, a2: u64, a3: u64, a4: u64, a5: u64, a6: SA) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f115(a0: u64, a1: u64, a2: u64, a3: u64, a4: u64, a5: SD2, a6: SA) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f116(a0: f64, a1: f64, a2: f64, a3: f64, a4: f64, a5: f64, a6: f64, a7: f64, a8: SD2, a9: f64) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f117(a0: f64, a1: f64, a2: f64, a3: f64, a4: f64, a5: f64, a6: f64, a7: SD2, a8: SF2) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f118(a0: u64, a1: u64, a2: u64, a3: u64, a4: u64, a5: &'static [u8]) { loop {} }
#[unsafe(no_mangle)] pub extern "C" fn f119(a0: SU3, a1: u64, a2: u64, a3: u64, a4: u64, a5: u64, a6: u64, a7: SA) -> SU3 { loop {} }
#[unsafe(no_mangle)] pub fn f120(a0: u64, a1: TS) -> SWithE { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f121(a0: (u64, u64, u64), a1: SArr, a2: [u8; 3], a3: &'static u8, a4: &'static str) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f122(a0: bool, a1: EC, a2: SB, a3: Result<u32, u32>, a4: u8) -> EC { loop {} }
#[unsafe(no_mangle)] pub fn f123(a0: S3I, a1: [u8; 8]) -> *const u8 { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f124(a0: SB9) -> (u64, u64, u64) { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f125(a0: S4H, a1: i128, a2: (f64, f64), a3: u64, a4: SI) -> SF3 { loop {} }
#[unsafe(no_mangle)] pub fn f126(a0: u128) -> [u8; 3] { loop {} }
#[unsafe(no_mangle)] pub fn f127(a0: u16, a1: i64, a2: EC, a3: SB9, a4: [u8; 0]) -> [u8; 3] { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f128(a0: SF2, a1: SFU, a2: EI, a3: [u64; 3], a4: &'static str) -> S4H { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f129(a0: (u64, u64, u64), a1: UDU) -> (f64, f64) { loop {} }
#[unsafe(no_mangle)] pub fn f130(a0: (), a1: SArr, a2: *const u8, a3: SF1) -> EC { loop {} }
#[unsafe(no_mangle)] pub fn f131(a0: S128) -> SPtr { loop {} }
#[unsafe(no_mangle)] pub fn f132(a0: SBool, a1: *const u8) -> EC { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f133(a0: SNest, a1: E8, a2: UFU, a3: (), a4: S2I, a5: SU3) -> u128 { loop {} }
#[unsafe(no_mangle)] pub fn f134(a0: EI, a1: SU3, a2: EI, a3: E8) -> [u64; 3] { loop {} }
#[unsafe(no_mangle)] pub fn f135(a0: SArr, a1: SF2, a2: TS) -> SUD { loop {} }
#[unsafe(no_mangle)] pub fn f136(a0: SNest, a1: bool, a2: SZ, a3: (f32, f32), a4: SWithE, a5: EC) -> bool { loop {} }
#[unsafe(no_mangle)] pub fn f137(a0: (u64, u64, u64), a1: [u8; 8], a2: SMix) -> [u64; 3] { loop {} }
#[unsafe(no_mangle)] pub fn f138(a0: SB3) -> i128 { loop {} }
#[unsafe(no_mangle)] pub fn f139(a0: UMix, a1: u32, a2: SB) -> UMix { loop {} }
#[unsafe(no_mangle)] pub fn f140(a0: UDU, a1: SDF, a2: EC, a3: &'static str) -> [u64; 3] { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f141(a0: SB9, a1: f64, a2: SFU, a3: u64) -> SB { loop {} }
#[unsafe(no_mangle)] pub fn f142(a0: UMix) -> bool { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f143(a0: UDU) -> f32 { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f144(a0: i64, a1: UDU) -> *const u8 { loop {} }
#[unsafe(no_mangle)] pub fn f145(a0: SZ) -> (f32, f32) { loop {} }
#[unsafe(no_mangle)] pub fn f146(a0: [u8; 8], a1: &'static u8, a2: u32) -> &'static [u8] { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f147(a0: char, a1: EI) -> UDU { loop {} }
#[unsafe(no_mangle)] pub fn f148(a0: SF2, a1: SChar) -> [u8; 9] { loop {} }
#[unsafe(no_mangle)] pub fn f149(a0: SD2, a1: SMix, a2: EI, a3: [u8; 3], a4: SA) -> UMix { loop {} }
#[unsafe(no_mangle)] pub fn f150(a0: UFU) -> i16 { loop {} }
#[unsafe(no_mangle)] pub fn f151(a0: [u8; 3]) -> (f32, f32) { loop {} }
#[unsafe(no_mangle)] pub fn f152(a0: S3I, a1: SI, a2: EI, a3: i128, a4: E8) -> (u8, u32) { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f153(a0: [u8; 3], a1: SChar, a2: SD3, a3: SB3) -> SZ { loop {} }
#[unsafe(no_mangle)] pub fn f154(a0: (u8, u16, u8), a1: (), a2: SDF, a3: TD, a4: i32, a5: &'static u8) -> i8 { loop {} }
#[unsafe(no_mangle)] pub fn f155(a0: UFU, a1: E8, a2: EI, a3: u64, a4: f32, a5: SAl) -> [u8; 3] { loop {} }
#[unsafe(no_mangle)] pub extern "rust-cold" fn f156(a0: Option<u128>, a1: SI, a2: SMix) -> u32 { loop {} }
#[unsafe(no_mangle)] pub fn f157(a0: EI, a1: UMix) -> EI { loop {} }
#[unsafe(no_mangle)] pub fn f158(a0: SNest, a1: SU5, a2: (f32, f32)) -> SB9 { loop {} }
#[unsafe(no_mangle)] pub fn f159(a0: SChar) -> SD3 { loop {} }
