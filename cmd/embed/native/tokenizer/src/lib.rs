use std::ffi::{c_char,CStr};
use std::sync::OnceLock;
use tokenizers::{Tokenizer,TruncationParams};

static TOKENIZER: OnceLock<Tokenizer> = OnceLock::new();

#[no_mangle]
pub extern "C" fn tokenizer_init() -> i32 {
    let Ok(mut tokenizer) = Tokenizer::from_file("/model/tokenizer.json") else {return -1};
    if tokenizer.with_truncation(Some(TruncationParams{max_length:96,..Default::default()})).is_err() {return -1}
    if TOKENIZER.set(tokenizer).is_err() {return -1}
    0
}

#[no_mangle]
pub unsafe extern "C" fn tokenize(input:*const c_char, output:*mut i64) -> i32 {
    let Ok(text) = CStr::from_ptr(input).to_str() else {return -1};
    let Some(tokenizer) = TOKENIZER.get() else {return -1};
    let Ok(tokens) = tokenizer.encode(text,true) else {return -1};
    let ids=tokens.get_ids();
    if ids.is_empty() || ids.len()>96 {return -1}
    for (index,token) in ids.iter().enumerate() {output.add(index).write(*token as i64)}
    ids.len() as i32
}
