// Code generated from rustc_attr_ir/src/lang_items.rs (rustc f5cedb83a) by a one-off script; keep in sync with the rustc revision. DO NOT EDIT.

package middle

import "cmd/compile/internal/rust/base"

const (
	// LangItemSized is the `#[lang = "sized"]` item.
	LangItemSized LangItem = iota
	// LangItemMetaSized is the `#[lang = "meta_sized"]` item.
	LangItemMetaSized
	// LangItemPointeeSized is the `#[lang = "pointee_sized"]` item.
	LangItemPointeeSized
	// LangItemUnsize is the `#[lang = "unsize"]` item.
	LangItemUnsize
	// LangItemAlignOf is the `#[lang = "mem_align_const"]` item.
	LangItemAlignOf
	// LangItemSizeOf is the `#[lang = "mem_size_const"]` item.
	LangItemSizeOf
	// LangItemOffsetOf is the `#[lang = "offset_of"]` item.
	LangItemOffsetOf
	// LangItemStructuralPeq is the `#[lang = "structural_peq"]` item.
	LangItemStructuralPeq
	// LangItemCopy is the `#[lang = "copy"]` item.
	LangItemCopy
	// LangItemClone is the `#[lang = "clone"]` item.
	LangItemClone
	// LangItemCloneFn is the `#[lang = "clone_fn"]` item.
	LangItemCloneFn
	// LangItemCloneFromFn is the `#[lang = "clone_from_fn"]` item.
	LangItemCloneFromFn
	// LangItemUseCloned is the `#[lang = "use_cloned"]` item.
	LangItemUseCloned
	// LangItemTrivialClone is the `#[lang = "trivial_clone"]` item.
	LangItemTrivialClone
	// LangItemSync is the `#[lang = "sync"]` item.
	LangItemSync
	// LangItemDiscriminantKind is the `#[lang = "discriminant_kind"]` item.
	LangItemDiscriminantKind
	// LangItemDiscriminant is the `#[lang = "discriminant_type"]` item.
	LangItemDiscriminant
	// LangItemPointeeTrait is the `#[lang = "pointee_trait"]` item.
	LangItemPointeeTrait
	// LangItemMetadata is the `#[lang = "metadata_type"]` item.
	LangItemMetadata
	// LangItemDynMetadata is the `#[lang = "dyn_metadata"]` item.
	LangItemDynMetadata
	// LangItemNonNull is the `#[lang = "non_null"]` item.
	LangItemNonNull
	// LangItemFreeze is the `#[lang = "freeze"]` item.
	LangItemFreeze
	// LangItemUnsafeUnpin is the `#[lang = "unsafe_unpin"]` item.
	LangItemUnsafeUnpin
	// LangItemFnPtrTrait is the `#[lang = "fn_ptr_trait"]` item.
	LangItemFnPtrTrait
	// LangItemFnPtrAsPtr is the `#[lang = "fn_ptr_as_ptr"]` item.
	LangItemFnPtrAsPtr
	// LangItemFnPtrFromPtr is the `#[lang = "fn_ptr_from_ptr"]` item.
	LangItemFnPtrFromPtr
	// LangItemCode is the `#[lang = "code"]` item.
	LangItemCode
	// LangItemDrop is the `#[lang = "drop"]` item.
	LangItemDrop
	// LangItemForget is the `#[lang = "forget"]` item.
	LangItemForget
	// LangItemDestruct is the `#[lang = "destruct"]` item.
	LangItemDestruct
	// LangItemAsyncDrop is the `#[lang = "async_drop"]` item.
	LangItemAsyncDrop
	// LangItemAsyncDropInPlace is the `#[lang = "async_drop_in_place"]` item.
	LangItemAsyncDropInPlace
	// LangItemCoerceUnsized is the `#[lang = "coerce_unsized"]` item.
	LangItemCoerceUnsized
	// LangItemDispatchFromDyn is the `#[lang = "dispatch_from_dyn"]` item.
	LangItemDispatchFromDyn
	// LangItemTryAsDyn is the `#[lang = "try_as_dyn"]` item.
	LangItemTryAsDyn
	// LangItemTransmuteOpts is the `#[lang = "transmute_opts"]` item.
	LangItemTransmuteOpts
	// LangItemTransmuteTrait is the `#[lang = "transmute_trait"]` item.
	LangItemTransmuteTrait
	// LangItemAdd is the `#[lang = "add"]` item.
	LangItemAdd
	// LangItemSub is the `#[lang = "sub"]` item.
	LangItemSub
	// LangItemMul is the `#[lang = "mul"]` item.
	LangItemMul
	// LangItemDiv is the `#[lang = "div"]` item.
	LangItemDiv
	// LangItemRem is the `#[lang = "rem"]` item.
	LangItemRem
	// LangItemNeg is the `#[lang = "neg"]` item.
	LangItemNeg
	// LangItemNot is the `#[lang = "not"]` item.
	LangItemNot
	// LangItemBitXor is the `#[lang = "bitxor"]` item.
	LangItemBitXor
	// LangItemBitAnd is the `#[lang = "bitand"]` item.
	LangItemBitAnd
	// LangItemBitOr is the `#[lang = "bitor"]` item.
	LangItemBitOr
	// LangItemShl is the `#[lang = "shl"]` item.
	LangItemShl
	// LangItemShr is the `#[lang = "shr"]` item.
	LangItemShr
	// LangItemAddAssign is the `#[lang = "add_assign"]` item.
	LangItemAddAssign
	// LangItemSubAssign is the `#[lang = "sub_assign"]` item.
	LangItemSubAssign
	// LangItemMulAssign is the `#[lang = "mul_assign"]` item.
	LangItemMulAssign
	// LangItemDivAssign is the `#[lang = "div_assign"]` item.
	LangItemDivAssign
	// LangItemRemAssign is the `#[lang = "rem_assign"]` item.
	LangItemRemAssign
	// LangItemBitXorAssign is the `#[lang = "bitxor_assign"]` item.
	LangItemBitXorAssign
	// LangItemBitAndAssign is the `#[lang = "bitand_assign"]` item.
	LangItemBitAndAssign
	// LangItemBitOrAssign is the `#[lang = "bitor_assign"]` item.
	LangItemBitOrAssign
	// LangItemShlAssign is the `#[lang = "shl_assign"]` item.
	LangItemShlAssign
	// LangItemShrAssign is the `#[lang = "shr_assign"]` item.
	LangItemShrAssign
	// LangItemIndex is the `#[lang = "index"]` item.
	LangItemIndex
	// LangItemIndexMut is the `#[lang = "index_mut"]` item.
	LangItemIndexMut
	// LangItemUnsafeCell is the `#[lang = "unsafe_cell"]` item.
	LangItemUnsafeCell
	// LangItemCovariantUnsafeCell is the `#[lang = "covariant_unsafe_cell"]` item.
	LangItemCovariantUnsafeCell
	// LangItemUnsafePinned is the `#[lang = "unsafe_pinned"]` item.
	LangItemUnsafePinned
	// LangItemVaArgSafe is the `#[lang = "va_arg_safe"]` item.
	LangItemVaArgSafe
	// LangItemVaList is the `#[lang = "va_list"]` item.
	LangItemVaList
	// LangItemComplex is the `#[lang = "complex"]` item.
	LangItemComplex
	// LangItemPpcF128 is the `#[lang = "ppcf128"]` item.
	LangItemPpcF128
	// LangItemDeref is the `#[lang = "deref"]` item.
	LangItemDeref
	// LangItemDerefMut is the `#[lang = "deref_mut"]` item.
	LangItemDerefMut
	// LangItemDerefPure is the `#[lang = "deref_pure"]` item.
	LangItemDerefPure
	// LangItemDerefTarget is the `#[lang = "deref_target"]` item.
	LangItemDerefTarget
	// LangItemReceiver is the `#[lang = "receiver"]` item.
	LangItemReceiver
	// LangItemReceiverTarget is the `#[lang = "receiver_target"]` item.
	LangItemReceiverTarget
	// LangItemLegacyReceiver is the `#[lang = "legacy_receiver"]` item.
	LangItemLegacyReceiver
	// LangItemFn is the `#[lang = "fn"]` item.
	LangItemFn
	// LangItemFnMut is the `#[lang = "fn_mut"]` item.
	LangItemFnMut
	// LangItemFnOnce is the `#[lang = "fn_once"]` item.
	LangItemFnOnce
	// LangItemFnStatic is the `#[lang = "fn_static"]` item.
	LangItemFnStatic
	// LangItemAsyncFn is the `#[lang = "async_fn"]` item.
	LangItemAsyncFn
	// LangItemAsyncFnMut is the `#[lang = "async_fn_mut"]` item.
	LangItemAsyncFnMut
	// LangItemAsyncFnOnce is the `#[lang = "async_fn_once"]` item.
	LangItemAsyncFnOnce
	// LangItemAsyncFnOnceOutput is the `#[lang = "async_fn_once_output"]` item.
	LangItemAsyncFnOnceOutput
	// LangItemCallOnceFuture is the `#[lang = "call_once_future"]` item.
	LangItemCallOnceFuture
	// LangItemCallRefFuture is the `#[lang = "call_ref_future"]` item.
	LangItemCallRefFuture
	// LangItemAsyncFnKindHelper is the `#[lang = "async_fn_kind_helper"]` item.
	LangItemAsyncFnKindHelper
	// LangItemAsyncFnKindUpvars is the `#[lang = "async_fn_kind_upvars"]` item.
	LangItemAsyncFnKindUpvars
	// LangItemFnOnceOutput is the `#[lang = "fn_once_output"]` item.
	LangItemFnOnceOutput
	// LangItemIterator is the `#[lang = "iterator"]` item.
	LangItemIterator
	// LangItemFusedIterator is the `#[lang = "fused_iterator"]` item.
	LangItemFusedIterator
	// LangItemFuture is the `#[lang = "future_trait"]` item.
	LangItemFuture
	// LangItemFutureOutput is the `#[lang = "future_output"]` item.
	LangItemFutureOutput
	// LangItemAsyncIterator is the `#[lang = "async_iterator"]` item.
	LangItemAsyncIterator
	// LangItemCoroutineState is the `#[lang = "coroutine_state"]` item.
	LangItemCoroutineState
	// LangItemCoroutine is the `#[lang = "coroutine"]` item.
	LangItemCoroutine
	// LangItemCoroutineReturn is the `#[lang = "coroutine_return"]` item.
	LangItemCoroutineReturn
	// LangItemCoroutineYield is the `#[lang = "coroutine_yield"]` item.
	LangItemCoroutineYield
	// LangItemCoroutineResume is the `#[lang = "coroutine_resume"]` item.
	LangItemCoroutineResume
	// LangItemUnpin is the `#[lang = "unpin"]` item.
	LangItemUnpin
	// LangItemPin is the `#[lang = "pin"]` item.
	LangItemPin
	// LangItemOrderingEnum is the `#[lang = "Ordering"]` item.
	LangItemOrderingEnum
	// LangItemPartialEq is the `#[lang = "eq"]` item.
	LangItemPartialEq
	// LangItemPartialOrd is the `#[lang = "partial_ord"]` item.
	LangItemPartialOrd
	// LangItemCVoid is the `#[lang = "c_void"]` item.
	LangItemCVoid
	// LangItemF16B is the `#[lang = "f16b"]` item.
	LangItemF16B
	// LangItemType is the `#[lang = "type_info"]` item.
	LangItemType
	// LangItemTypeGeneric is the `#[lang = "type_info_generic"]` item.
	LangItemTypeGeneric
	// LangItemTypeId is the `#[lang = "type_id"]` item.
	LangItemTypeId
	// LangItemPanic is the `#[lang = "panic"]` item.
	LangItemPanic
	// LangItemPanicNounwind is the `#[lang = "panic_nounwind"]` item.
	LangItemPanicNounwind
	// LangItemPanicFmt is the `#[lang = "panic_fmt"]` item.
	LangItemPanicFmt
	// LangItemPanicDisplay is the `#[lang = "panic_display"]` item.
	LangItemPanicDisplay
	// LangItemConstPanicFmt is the `#[lang = "const_panic_fmt"]` item.
	LangItemConstPanicFmt
	// LangItemPanicBoundsCheck is the `#[lang = "panic_bounds_check"]` item.
	LangItemPanicBoundsCheck
	// LangItemPanicMisalignedPointerDereference is the `#[lang = "panic_misaligned_pointer_dereference"]` item.
	LangItemPanicMisalignedPointerDereference
	// LangItemPanicInfo is the `#[lang = "panic_info"]` item.
	LangItemPanicInfo
	// LangItemPanicLocation is the `#[lang = "panic_location"]` item.
	LangItemPanicLocation
	// LangItemPanicImpl is the `#[lang = "panic_impl"]` item.
	LangItemPanicImpl
	// LangItemPanicCannotUnwind is the `#[lang = "panic_cannot_unwind"]` item.
	LangItemPanicCannotUnwind
	// LangItemPanicInCleanup is the `#[lang = "panic_in_cleanup"]` item.
	LangItemPanicInCleanup
	// LangItemPanicAddOverflow is the `#[lang = "panic_const_add_overflow"]` item.
	LangItemPanicAddOverflow
	// LangItemPanicSubOverflow is the `#[lang = "panic_const_sub_overflow"]` item.
	LangItemPanicSubOverflow
	// LangItemPanicMulOverflow is the `#[lang = "panic_const_mul_overflow"]` item.
	LangItemPanicMulOverflow
	// LangItemPanicDivOverflow is the `#[lang = "panic_const_div_overflow"]` item.
	LangItemPanicDivOverflow
	// LangItemPanicRemOverflow is the `#[lang = "panic_const_rem_overflow"]` item.
	LangItemPanicRemOverflow
	// LangItemPanicNegOverflow is the `#[lang = "panic_const_neg_overflow"]` item.
	LangItemPanicNegOverflow
	// LangItemPanicShrOverflow is the `#[lang = "panic_const_shr_overflow"]` item.
	LangItemPanicShrOverflow
	// LangItemPanicShlOverflow is the `#[lang = "panic_const_shl_overflow"]` item.
	LangItemPanicShlOverflow
	// LangItemPanicDivZero is the `#[lang = "panic_const_div_by_zero"]` item.
	LangItemPanicDivZero
	// LangItemPanicRemZero is the `#[lang = "panic_const_rem_by_zero"]` item.
	LangItemPanicRemZero
	// LangItemPanicCoroutineResumed is the `#[lang = "panic_const_coroutine_resumed"]` item.
	LangItemPanicCoroutineResumed
	// LangItemPanicAsyncFnResumed is the `#[lang = "panic_const_async_fn_resumed"]` item.
	LangItemPanicAsyncFnResumed
	// LangItemPanicAsyncGenFnResumed is the `#[lang = "panic_const_async_gen_fn_resumed"]` item.
	LangItemPanicAsyncGenFnResumed
	// LangItemPanicGenFnNone is the `#[lang = "panic_const_gen_fn_none"]` item.
	LangItemPanicGenFnNone
	// LangItemPanicCoroutineResumedPanic is the `#[lang = "panic_const_coroutine_resumed_panic"]` item.
	LangItemPanicCoroutineResumedPanic
	// LangItemPanicAsyncFnResumedPanic is the `#[lang = "panic_const_async_fn_resumed_panic"]` item.
	LangItemPanicAsyncFnResumedPanic
	// LangItemPanicAsyncGenFnResumedPanic is the `#[lang = "panic_const_async_gen_fn_resumed_panic"]` item.
	LangItemPanicAsyncGenFnResumedPanic
	// LangItemPanicGenFnNonePanic is the `#[lang = "panic_const_gen_fn_none_panic"]` item.
	LangItemPanicGenFnNonePanic
	// LangItemPanicNullPointerDereference is the `#[lang = "panic_null_pointer_dereference"]` item.
	LangItemPanicNullPointerDereference
	// LangItemPanicNullReferenceConstructed is the `#[lang = "panic_null_reference_constructed"]` item.
	LangItemPanicNullReferenceConstructed
	// LangItemPanicInvalidEnumConstruction is the `#[lang = "panic_invalid_enum_construction"]` item.
	LangItemPanicInvalidEnumConstruction
	// LangItemPanicCoroutineResumedDrop is the `#[lang = "panic_const_coroutine_resumed_drop"]` item.
	LangItemPanicCoroutineResumedDrop
	// LangItemPanicAsyncFnResumedDrop is the `#[lang = "panic_const_async_fn_resumed_drop"]` item.
	LangItemPanicAsyncFnResumedDrop
	// LangItemPanicAsyncGenFnResumedDrop is the `#[lang = "panic_const_async_gen_fn_resumed_drop"]` item.
	LangItemPanicAsyncGenFnResumedDrop
	// LangItemPanicGenFnNoneDrop is the `#[lang = "panic_const_gen_fn_none_drop"]` item.
	LangItemPanicGenFnNoneDrop
	// LangItemBeginPanic is the `#[lang = "begin_panic"]` item.
	LangItemBeginPanic
	// LangItemFormatArgument is the `#[lang = "format_argument"]` item.
	LangItemFormatArgument
	// LangItemFormatArguments is the `#[lang = "format_arguments"]` item.
	LangItemFormatArguments
	// LangItemDropGlue is the `#[lang = "drop_glue"]` item.
	LangItemDropGlue
	// LangItemAllocLayout is the `#[lang = "alloc_layout"]` item.
	LangItemAllocLayout
	// LangItemStart is the `#[lang = "start"]` item.
	LangItemStart
	// LangItemEhPersonality is the `#[lang = "eh_personality"]` item.
	LangItemEhPersonality
	// LangItemCompilerMove is the `#[lang = "compiler_move"]` item.
	LangItemCompilerMove
	// LangItemCompilerCopy is the `#[lang = "compiler_copy"]` item.
	LangItemCompilerCopy
	// LangItemOwnedBox is the `#[lang = "owned_box"]` item.
	LangItemOwnedBox
	// LangItemGlobalAlloc is the `#[lang = "global_alloc_ty"]` item.
	LangItemGlobalAlloc
	// LangItemPhantomData is the `#[lang = "phantom_data"]` item.
	LangItemPhantomData
	// LangItemManuallyDrop is the `#[lang = "manually_drop"]` item.
	LangItemManuallyDrop
	// LangItemMaybeDangling is the `#[lang = "maybe_dangling"]` item.
	LangItemMaybeDangling
	// LangItemBikeshedGuaranteedNoDrop is the `#[lang = "bikeshed_guaranteed_no_drop"]` item.
	LangItemBikeshedGuaranteedNoDrop
	// LangItemMaybeUninit is the `#[lang = "maybe_uninit"]` item.
	LangItemMaybeUninit
	// LangItemTermination is the `#[lang = "termination"]` item.
	LangItemTermination
	// LangItemTry is the `#[lang = "Try"]` item.
	LangItemTry
	// LangItemTuple is the `#[lang = "tuple_trait"]` item.
	LangItemTuple
	// LangItemSliceLen is the `#[lang = "slice_len_fn"]` item.
	LangItemSliceLen
	// LangItemTryTraitFromResidual is the `#[lang = "from_residual"]` item.
	LangItemTryTraitFromResidual
	// LangItemTryTraitFromOutput is the `#[lang = "from_output"]` item.
	LangItemTryTraitFromOutput
	// LangItemTryTraitBranch is the `#[lang = "branch"]` item.
	LangItemTryTraitBranch
	// LangItemTryTraitFromYeet is the `#[lang = "from_yeet"]` item.
	LangItemTryTraitFromYeet
	// LangItemResidualIntoTryType is the `#[lang = "into_try_type"]` item.
	LangItemResidualIntoTryType
	// LangItemCoercePointeeValidated is the `#[lang = "coerce_pointee_validated"]` item.
	LangItemCoercePointeeValidated
	// LangItemConstParamTy is the `#[lang = "const_param_ty"]` item.
	LangItemConstParamTy
	// LangItemPoll is the `#[lang = "Poll"]` item.
	LangItemPoll
	// LangItemPollReady is the `#[lang = "Ready"]` item.
	LangItemPollReady
	// LangItemPollPending is the `#[lang = "Pending"]` item.
	LangItemPollPending
	// LangItemAsyncGenReady is the `#[lang = "AsyncGenReady"]` item.
	LangItemAsyncGenReady
	// LangItemAsyncGenPending is the `#[lang = "AsyncGenPending"]` item.
	LangItemAsyncGenPending
	// LangItemAsyncGenFinished is the `#[lang = "AsyncGenFinished"]` item.
	LangItemAsyncGenFinished
	// LangItemResumeTy is the `#[lang = "ResumeTy"]` item.
	LangItemResumeTy
	// LangItemGetContext is the `#[lang = "get_context"]` item.
	LangItemGetContext
	// LangItemContext is the `#[lang = "Context"]` item.
	LangItemContext
	// LangItemFuturePoll is the `#[lang = "poll"]` item.
	LangItemFuturePoll
	// LangItemAsyncIteratorPollNext is the `#[lang = "async_iterator_poll_next"]` item.
	LangItemAsyncIteratorPollNext
	// LangItemIntoAsyncIterIntoIter is the `#[lang = "into_async_iter_into_iter"]` item.
	LangItemIntoAsyncIterIntoIter
	// LangItemOption is the `#[lang = "Option"]` item.
	LangItemOption
	// LangItemOptionSome is the `#[lang = "Some"]` item.
	LangItemOptionSome
	// LangItemOptionNone is the `#[lang = "None"]` item.
	LangItemOptionNone
	// LangItemResultOk is the `#[lang = "Ok"]` item.
	LangItemResultOk
	// LangItemResultErr is the `#[lang = "Err"]` item.
	LangItemResultErr
	// LangItemControlFlowContinue is the `#[lang = "Continue"]` item.
	LangItemControlFlowContinue
	// LangItemControlFlowBreak is the `#[lang = "Break"]` item.
	LangItemControlFlowBreak
	// LangItemIntoFutureIntoFuture is the `#[lang = "into_future"]` item.
	LangItemIntoFutureIntoFuture
	// LangItemIntoIterIntoIter is the `#[lang = "into_iter"]` item.
	LangItemIntoIterIntoIter
	// LangItemIteratorNext is the `#[lang = "next"]` item.
	LangItemIteratorNext
	// LangItemPinNewUnchecked is the `#[lang = "new_unchecked"]` item.
	LangItemPinNewUnchecked
	// LangItemRangeFrom is the `#[lang = "RangeFrom"]` item.
	LangItemRangeFrom
	// LangItemRangeFull is the `#[lang = "RangeFull"]` item.
	LangItemRangeFull
	// LangItemRangeInclusiveStruct is the `#[lang = "RangeInclusive"]` item.
	LangItemRangeInclusiveStruct
	// LangItemRangeInclusiveNew is the `#[lang = "range_inclusive_new"]` item.
	LangItemRangeInclusiveNew
	// LangItemRange is the `#[lang = "Range"]` item.
	LangItemRange
	// LangItemRangeToInclusive is the `#[lang = "RangeToInclusive"]` item.
	LangItemRangeToInclusive
	// LangItemRangeTo is the `#[lang = "RangeTo"]` item.
	LangItemRangeTo
	// LangItemRangeMax is the `#[lang = "RangeMax"]` item.
	LangItemRangeMax
	// LangItemRangeMin is the `#[lang = "RangeMin"]` item.
	LangItemRangeMin
	// LangItemRangeSub is the `#[lang = "RangeSub"]` item.
	LangItemRangeSub
	// LangItemRangeFromCopy is the `#[lang = "RangeFromCopy"]` item.
	LangItemRangeFromCopy
	// LangItemRangeCopy is the `#[lang = "RangeCopy"]` item.
	LangItemRangeCopy
	// LangItemRangeInclusiveCopy is the `#[lang = "RangeInclusiveCopy"]` item.
	LangItemRangeInclusiveCopy
	// LangItemRangeToInclusiveCopy is the `#[lang = "RangeToInclusiveCopy"]` item.
	LangItemRangeToInclusiveCopy
	// LangItemString is the `#[lang = "String"]` item.
	LangItemString
	// LangItemCStr is the `#[lang = "CStr"]` item.
	LangItemCStr
	// LangItemContractBuildCheckEnsures is the `#[lang = "contract_build_check_ensures"]` item.
	LangItemContractBuildCheckEnsures
	// LangItemContractCheckRequires is the `#[lang = "contract_check_requires"]` item.
	LangItemContractCheckRequires
	// LangItemDefaultTrait4 is the `#[lang = "default_trait4"]` item.
	LangItemDefaultTrait4
	// LangItemDefaultTrait3 is the `#[lang = "default_trait3"]` item.
	LangItemDefaultTrait3
	// LangItemDefaultTrait2 is the `#[lang = "default_trait2"]` item.
	LangItemDefaultTrait2
	// LangItemDefaultTrait1 is the `#[lang = "default_trait1"]` item.
	LangItemDefaultTrait1
	// LangItemContractCheckEnsures is the `#[lang = "contract_check_ensures"]` item.
	LangItemContractCheckEnsures
	// LangItemReborrow is the `#[lang = "reborrow"]` item.
	LangItemReborrow
	// LangItemCoerceShared is the `#[lang = "coerce_shared"]` item.
	LangItemCoerceShared
	// LangItemFieldRepresentingType is the `#[lang = "field_representing_type"]` item.
	LangItemFieldRepresentingType
	// LangItemField is the `#[lang = "field"]` item.
	LangItemField
	// LangItemFieldBase is the `#[lang = "field_base"]` item.
	LangItemFieldBase
	// LangItemFieldType is the `#[lang = "field_type"]` item.
	LangItemFieldType
	// LangItemFieldOffset is the `#[lang = "field_offset"]` item.
	LangItemFieldOffset
	// LangItemFrom is the `#[lang = "From"]` item.
	LangItemFrom
	// LangItemFromFn is the `#[lang = "from"]` item.
	LangItemFromFn
	// LangItemFnPtr is the `#[lang = "FnPtr"]` item.
	LangItemFnPtr
	// NumLangItems is the number of lang items.
	NumLangItems
)

var langItemNames = [NumLangItems]string{
	LangItemSized:               "sized",
	LangItemMetaSized:           "meta_sized",
	LangItemPointeeSized:        "pointee_sized",
	LangItemUnsize:              "unsize",
	LangItemAlignOf:             "mem_align_const",
	LangItemSizeOf:              "mem_size_const",
	LangItemOffsetOf:            "offset_of",
	LangItemStructuralPeq:       "structural_peq",
	LangItemCopy:                "copy",
	LangItemClone:               "clone",
	LangItemCloneFn:             "clone_fn",
	LangItemCloneFromFn:         "clone_from_fn",
	LangItemUseCloned:           "use_cloned",
	LangItemTrivialClone:        "trivial_clone",
	LangItemSync:                "sync",
	LangItemDiscriminantKind:    "discriminant_kind",
	LangItemDiscriminant:        "discriminant_type",
	LangItemPointeeTrait:        "pointee_trait",
	LangItemMetadata:            "metadata_type",
	LangItemDynMetadata:         "dyn_metadata",
	LangItemNonNull:             "non_null",
	LangItemFreeze:              "freeze",
	LangItemUnsafeUnpin:         "unsafe_unpin",
	LangItemFnPtrTrait:          "fn_ptr_trait",
	LangItemFnPtrAsPtr:          "fn_ptr_as_ptr",
	LangItemFnPtrFromPtr:        "fn_ptr_from_ptr",
	LangItemCode:                "code",
	LangItemDrop:                "drop",
	LangItemForget:              "forget",
	LangItemDestruct:            "destruct",
	LangItemAsyncDrop:           "async_drop",
	LangItemAsyncDropInPlace:    "async_drop_in_place",
	LangItemCoerceUnsized:       "coerce_unsized",
	LangItemDispatchFromDyn:     "dispatch_from_dyn",
	LangItemTryAsDyn:            "try_as_dyn",
	LangItemTransmuteOpts:       "transmute_opts",
	LangItemTransmuteTrait:      "transmute_trait",
	LangItemAdd:                 "add",
	LangItemSub:                 "sub",
	LangItemMul:                 "mul",
	LangItemDiv:                 "div",
	LangItemRem:                 "rem",
	LangItemNeg:                 "neg",
	LangItemNot:                 "not",
	LangItemBitXor:              "bitxor",
	LangItemBitAnd:              "bitand",
	LangItemBitOr:               "bitor",
	LangItemShl:                 "shl",
	LangItemShr:                 "shr",
	LangItemAddAssign:           "add_assign",
	LangItemSubAssign:           "sub_assign",
	LangItemMulAssign:           "mul_assign",
	LangItemDivAssign:           "div_assign",
	LangItemRemAssign:           "rem_assign",
	LangItemBitXorAssign:        "bitxor_assign",
	LangItemBitAndAssign:        "bitand_assign",
	LangItemBitOrAssign:         "bitor_assign",
	LangItemShlAssign:           "shl_assign",
	LangItemShrAssign:           "shr_assign",
	LangItemIndex:               "index",
	LangItemIndexMut:            "index_mut",
	LangItemUnsafeCell:          "unsafe_cell",
	LangItemCovariantUnsafeCell: "covariant_unsafe_cell",
	LangItemUnsafePinned:        "unsafe_pinned",
	LangItemVaArgSafe:           "va_arg_safe",
	LangItemVaList:              "va_list",
	LangItemComplex:             "complex",
	LangItemPpcF128:             "ppcf128",
	LangItemDeref:               "deref",
	LangItemDerefMut:            "deref_mut",
	LangItemDerefPure:           "deref_pure",
	LangItemDerefTarget:         "deref_target",
	LangItemReceiver:            "receiver",
	LangItemReceiverTarget:      "receiver_target",
	LangItemLegacyReceiver:      "legacy_receiver",
	LangItemFn:                  "fn",
	LangItemFnMut:               "fn_mut",
	LangItemFnOnce:              "fn_once",
	LangItemFnStatic:            "fn_static",
	LangItemAsyncFn:             "async_fn",
	LangItemAsyncFnMut:          "async_fn_mut",
	LangItemAsyncFnOnce:         "async_fn_once",
	LangItemAsyncFnOnceOutput:   "async_fn_once_output",
	LangItemCallOnceFuture:      "call_once_future",
	LangItemCallRefFuture:       "call_ref_future",
	LangItemAsyncFnKindHelper:   "async_fn_kind_helper",
	LangItemAsyncFnKindUpvars:   "async_fn_kind_upvars",
	LangItemFnOnceOutput:        "fn_once_output",
	LangItemIterator:            "iterator",
	LangItemFusedIterator:       "fused_iterator",
	LangItemFuture:              "future_trait",
	LangItemFutureOutput:        "future_output",
	LangItemAsyncIterator:       "async_iterator",
	LangItemCoroutineState:      "coroutine_state",
	LangItemCoroutine:           "coroutine",
	LangItemCoroutineReturn:     "coroutine_return",
	LangItemCoroutineYield:      "coroutine_yield",
	LangItemCoroutineResume:     "coroutine_resume",
	LangItemUnpin:               "unpin",
	LangItemPin:                 "pin",
	LangItemOrderingEnum:        "Ordering",
	LangItemPartialEq:           "eq",
	LangItemPartialOrd:          "partial_ord",
	LangItemCVoid:               "c_void",
	LangItemF16B:                "f16b",
	LangItemType:                "type_info",
	LangItemTypeGeneric:         "type_info_generic",
	LangItemTypeId:              "type_id",
	LangItemPanic:               "panic",
	LangItemPanicNounwind:       "panic_nounwind",
	LangItemPanicFmt:            "panic_fmt",
	LangItemPanicDisplay:        "panic_display",
	LangItemConstPanicFmt:       "const_panic_fmt",
	LangItemPanicBoundsCheck:    "panic_bounds_check",
	LangItemPanicMisalignedPointerDereference: "panic_misaligned_pointer_dereference",
	LangItemPanicInfo:                         "panic_info",
	LangItemPanicLocation:                     "panic_location",
	LangItemPanicImpl:                         "panic_impl",
	LangItemPanicCannotUnwind:                 "panic_cannot_unwind",
	LangItemPanicInCleanup:                    "panic_in_cleanup",
	LangItemPanicAddOverflow:                  "panic_const_add_overflow",
	LangItemPanicSubOverflow:                  "panic_const_sub_overflow",
	LangItemPanicMulOverflow:                  "panic_const_mul_overflow",
	LangItemPanicDivOverflow:                  "panic_const_div_overflow",
	LangItemPanicRemOverflow:                  "panic_const_rem_overflow",
	LangItemPanicNegOverflow:                  "panic_const_neg_overflow",
	LangItemPanicShrOverflow:                  "panic_const_shr_overflow",
	LangItemPanicShlOverflow:                  "panic_const_shl_overflow",
	LangItemPanicDivZero:                      "panic_const_div_by_zero",
	LangItemPanicRemZero:                      "panic_const_rem_by_zero",
	LangItemPanicCoroutineResumed:             "panic_const_coroutine_resumed",
	LangItemPanicAsyncFnResumed:               "panic_const_async_fn_resumed",
	LangItemPanicAsyncGenFnResumed:            "panic_const_async_gen_fn_resumed",
	LangItemPanicGenFnNone:                    "panic_const_gen_fn_none",
	LangItemPanicCoroutineResumedPanic:        "panic_const_coroutine_resumed_panic",
	LangItemPanicAsyncFnResumedPanic:          "panic_const_async_fn_resumed_panic",
	LangItemPanicAsyncGenFnResumedPanic:       "panic_const_async_gen_fn_resumed_panic",
	LangItemPanicGenFnNonePanic:               "panic_const_gen_fn_none_panic",
	LangItemPanicNullPointerDereference:       "panic_null_pointer_dereference",
	LangItemPanicNullReferenceConstructed:     "panic_null_reference_constructed",
	LangItemPanicInvalidEnumConstruction:      "panic_invalid_enum_construction",
	LangItemPanicCoroutineResumedDrop:         "panic_const_coroutine_resumed_drop",
	LangItemPanicAsyncFnResumedDrop:           "panic_const_async_fn_resumed_drop",
	LangItemPanicAsyncGenFnResumedDrop:        "panic_const_async_gen_fn_resumed_drop",
	LangItemPanicGenFnNoneDrop:                "panic_const_gen_fn_none_drop",
	LangItemBeginPanic:                        "begin_panic",
	LangItemFormatArgument:                    "format_argument",
	LangItemFormatArguments:                   "format_arguments",
	LangItemDropGlue:                          "drop_glue",
	LangItemAllocLayout:                       "alloc_layout",
	LangItemStart:                             "start",
	LangItemEhPersonality:                     "eh_personality",
	LangItemCompilerMove:                      "compiler_move",
	LangItemCompilerCopy:                      "compiler_copy",
	LangItemOwnedBox:                          "owned_box",
	LangItemGlobalAlloc:                       "global_alloc_ty",
	LangItemPhantomData:                       "phantom_data",
	LangItemManuallyDrop:                      "manually_drop",
	LangItemMaybeDangling:                     "maybe_dangling",
	LangItemBikeshedGuaranteedNoDrop:          "bikeshed_guaranteed_no_drop",
	LangItemMaybeUninit:                       "maybe_uninit",
	LangItemTermination:                       "termination",
	LangItemTry:                               "Try",
	LangItemTuple:                             "tuple_trait",
	LangItemSliceLen:                          "slice_len_fn",
	LangItemTryTraitFromResidual:              "from_residual",
	LangItemTryTraitFromOutput:                "from_output",
	LangItemTryTraitBranch:                    "branch",
	LangItemTryTraitFromYeet:                  "from_yeet",
	LangItemResidualIntoTryType:               "into_try_type",
	LangItemCoercePointeeValidated:            "coerce_pointee_validated",
	LangItemConstParamTy:                      "const_param_ty",
	LangItemPoll:                              "Poll",
	LangItemPollReady:                         "Ready",
	LangItemPollPending:                       "Pending",
	LangItemAsyncGenReady:                     "AsyncGenReady",
	LangItemAsyncGenPending:                   "AsyncGenPending",
	LangItemAsyncGenFinished:                  "AsyncGenFinished",
	LangItemResumeTy:                          "ResumeTy",
	LangItemGetContext:                        "get_context",
	LangItemContext:                           "Context",
	LangItemFuturePoll:                        "poll",
	LangItemAsyncIteratorPollNext:             "async_iterator_poll_next",
	LangItemIntoAsyncIterIntoIter:             "into_async_iter_into_iter",
	LangItemOption:                            "Option",
	LangItemOptionSome:                        "Some",
	LangItemOptionNone:                        "None",
	LangItemResultOk:                          "Ok",
	LangItemResultErr:                         "Err",
	LangItemControlFlowContinue:               "Continue",
	LangItemControlFlowBreak:                  "Break",
	LangItemIntoFutureIntoFuture:              "into_future",
	LangItemIntoIterIntoIter:                  "into_iter",
	LangItemIteratorNext:                      "next",
	LangItemPinNewUnchecked:                   "new_unchecked",
	LangItemRangeFrom:                         "RangeFrom",
	LangItemRangeFull:                         "RangeFull",
	LangItemRangeInclusiveStruct:              "RangeInclusive",
	LangItemRangeInclusiveNew:                 "range_inclusive_new",
	LangItemRange:                             "Range",
	LangItemRangeToInclusive:                  "RangeToInclusive",
	LangItemRangeTo:                           "RangeTo",
	LangItemRangeMax:                          "RangeMax",
	LangItemRangeMin:                          "RangeMin",
	LangItemRangeSub:                          "RangeSub",
	LangItemRangeFromCopy:                     "RangeFromCopy",
	LangItemRangeCopy:                         "RangeCopy",
	LangItemRangeInclusiveCopy:                "RangeInclusiveCopy",
	LangItemRangeToInclusiveCopy:              "RangeToInclusiveCopy",
	LangItemString:                            "String",
	LangItemCStr:                              "CStr",
	LangItemContractBuildCheckEnsures:         "contract_build_check_ensures",
	LangItemContractCheckRequires:             "contract_check_requires",
	LangItemDefaultTrait4:                     "default_trait4",
	LangItemDefaultTrait3:                     "default_trait3",
	LangItemDefaultTrait2:                     "default_trait2",
	LangItemDefaultTrait1:                     "default_trait1",
	LangItemContractCheckEnsures:              "contract_check_ensures",
	LangItemReborrow:                          "reborrow",
	LangItemCoerceShared:                      "coerce_shared",
	LangItemFieldRepresentingType:             "field_representing_type",
	LangItemField:                             "field",
	LangItemFieldBase:                         "field_base",
	LangItemFieldType:                         "field_type",
	LangItemFieldOffset:                       "field_offset",
	LangItemFrom:                              "From",
	LangItemFromFn:                            "from",
	LangItemFnPtr:                             "FnPtr",
}

var langItemVariants = [NumLangItems]string{
	LangItemSized:               "Sized",
	LangItemMetaSized:           "MetaSized",
	LangItemPointeeSized:        "PointeeSized",
	LangItemUnsize:              "Unsize",
	LangItemAlignOf:             "AlignOf",
	LangItemSizeOf:              "SizeOf",
	LangItemOffsetOf:            "OffsetOf",
	LangItemStructuralPeq:       "StructuralPeq",
	LangItemCopy:                "Copy",
	LangItemClone:               "Clone",
	LangItemCloneFn:             "CloneFn",
	LangItemCloneFromFn:         "CloneFromFn",
	LangItemUseCloned:           "UseCloned",
	LangItemTrivialClone:        "TrivialClone",
	LangItemSync:                "Sync",
	LangItemDiscriminantKind:    "DiscriminantKind",
	LangItemDiscriminant:        "Discriminant",
	LangItemPointeeTrait:        "PointeeTrait",
	LangItemMetadata:            "Metadata",
	LangItemDynMetadata:         "DynMetadata",
	LangItemNonNull:             "NonNull",
	LangItemFreeze:              "Freeze",
	LangItemUnsafeUnpin:         "UnsafeUnpin",
	LangItemFnPtrTrait:          "FnPtrTrait",
	LangItemFnPtrAsPtr:          "FnPtrAsPtr",
	LangItemFnPtrFromPtr:        "FnPtrFromPtr",
	LangItemCode:                "Code",
	LangItemDrop:                "Drop",
	LangItemForget:              "Forget",
	LangItemDestruct:            "Destruct",
	LangItemAsyncDrop:           "AsyncDrop",
	LangItemAsyncDropInPlace:    "AsyncDropInPlace",
	LangItemCoerceUnsized:       "CoerceUnsized",
	LangItemDispatchFromDyn:     "DispatchFromDyn",
	LangItemTryAsDyn:            "TryAsDyn",
	LangItemTransmuteOpts:       "TransmuteOpts",
	LangItemTransmuteTrait:      "TransmuteTrait",
	LangItemAdd:                 "Add",
	LangItemSub:                 "Sub",
	LangItemMul:                 "Mul",
	LangItemDiv:                 "Div",
	LangItemRem:                 "Rem",
	LangItemNeg:                 "Neg",
	LangItemNot:                 "Not",
	LangItemBitXor:              "BitXor",
	LangItemBitAnd:              "BitAnd",
	LangItemBitOr:               "BitOr",
	LangItemShl:                 "Shl",
	LangItemShr:                 "Shr",
	LangItemAddAssign:           "AddAssign",
	LangItemSubAssign:           "SubAssign",
	LangItemMulAssign:           "MulAssign",
	LangItemDivAssign:           "DivAssign",
	LangItemRemAssign:           "RemAssign",
	LangItemBitXorAssign:        "BitXorAssign",
	LangItemBitAndAssign:        "BitAndAssign",
	LangItemBitOrAssign:         "BitOrAssign",
	LangItemShlAssign:           "ShlAssign",
	LangItemShrAssign:           "ShrAssign",
	LangItemIndex:               "Index",
	LangItemIndexMut:            "IndexMut",
	LangItemUnsafeCell:          "UnsafeCell",
	LangItemCovariantUnsafeCell: "CovariantUnsafeCell",
	LangItemUnsafePinned:        "UnsafePinned",
	LangItemVaArgSafe:           "VaArgSafe",
	LangItemVaList:              "VaList",
	LangItemComplex:             "Complex",
	LangItemPpcF128:             "PpcF128",
	LangItemDeref:               "Deref",
	LangItemDerefMut:            "DerefMut",
	LangItemDerefPure:           "DerefPure",
	LangItemDerefTarget:         "DerefTarget",
	LangItemReceiver:            "Receiver",
	LangItemReceiverTarget:      "ReceiverTarget",
	LangItemLegacyReceiver:      "LegacyReceiver",
	LangItemFn:                  "Fn",
	LangItemFnMut:               "FnMut",
	LangItemFnOnce:              "FnOnce",
	LangItemFnStatic:            "FnStatic",
	LangItemAsyncFn:             "AsyncFn",
	LangItemAsyncFnMut:          "AsyncFnMut",
	LangItemAsyncFnOnce:         "AsyncFnOnce",
	LangItemAsyncFnOnceOutput:   "AsyncFnOnceOutput",
	LangItemCallOnceFuture:      "CallOnceFuture",
	LangItemCallRefFuture:       "CallRefFuture",
	LangItemAsyncFnKindHelper:   "AsyncFnKindHelper",
	LangItemAsyncFnKindUpvars:   "AsyncFnKindUpvars",
	LangItemFnOnceOutput:        "FnOnceOutput",
	LangItemIterator:            "Iterator",
	LangItemFusedIterator:       "FusedIterator",
	LangItemFuture:              "Future",
	LangItemFutureOutput:        "FutureOutput",
	LangItemAsyncIterator:       "AsyncIterator",
	LangItemCoroutineState:      "CoroutineState",
	LangItemCoroutine:           "Coroutine",
	LangItemCoroutineReturn:     "CoroutineReturn",
	LangItemCoroutineYield:      "CoroutineYield",
	LangItemCoroutineResume:     "CoroutineResume",
	LangItemUnpin:               "Unpin",
	LangItemPin:                 "Pin",
	LangItemOrderingEnum:        "OrderingEnum",
	LangItemPartialEq:           "PartialEq",
	LangItemPartialOrd:          "PartialOrd",
	LangItemCVoid:               "CVoid",
	LangItemF16B:                "F16B",
	LangItemType:                "Type",
	LangItemTypeGeneric:         "TypeGeneric",
	LangItemTypeId:              "TypeId",
	LangItemPanic:               "Panic",
	LangItemPanicNounwind:       "PanicNounwind",
	LangItemPanicFmt:            "PanicFmt",
	LangItemPanicDisplay:        "PanicDisplay",
	LangItemConstPanicFmt:       "ConstPanicFmt",
	LangItemPanicBoundsCheck:    "PanicBoundsCheck",
	LangItemPanicMisalignedPointerDereference: "PanicMisalignedPointerDereference",
	LangItemPanicInfo:                         "PanicInfo",
	LangItemPanicLocation:                     "PanicLocation",
	LangItemPanicImpl:                         "PanicImpl",
	LangItemPanicCannotUnwind:                 "PanicCannotUnwind",
	LangItemPanicInCleanup:                    "PanicInCleanup",
	LangItemPanicAddOverflow:                  "PanicAddOverflow",
	LangItemPanicSubOverflow:                  "PanicSubOverflow",
	LangItemPanicMulOverflow:                  "PanicMulOverflow",
	LangItemPanicDivOverflow:                  "PanicDivOverflow",
	LangItemPanicRemOverflow:                  "PanicRemOverflow",
	LangItemPanicNegOverflow:                  "PanicNegOverflow",
	LangItemPanicShrOverflow:                  "PanicShrOverflow",
	LangItemPanicShlOverflow:                  "PanicShlOverflow",
	LangItemPanicDivZero:                      "PanicDivZero",
	LangItemPanicRemZero:                      "PanicRemZero",
	LangItemPanicCoroutineResumed:             "PanicCoroutineResumed",
	LangItemPanicAsyncFnResumed:               "PanicAsyncFnResumed",
	LangItemPanicAsyncGenFnResumed:            "PanicAsyncGenFnResumed",
	LangItemPanicGenFnNone:                    "PanicGenFnNone",
	LangItemPanicCoroutineResumedPanic:        "PanicCoroutineResumedPanic",
	LangItemPanicAsyncFnResumedPanic:          "PanicAsyncFnResumedPanic",
	LangItemPanicAsyncGenFnResumedPanic:       "PanicAsyncGenFnResumedPanic",
	LangItemPanicGenFnNonePanic:               "PanicGenFnNonePanic",
	LangItemPanicNullPointerDereference:       "PanicNullPointerDereference",
	LangItemPanicNullReferenceConstructed:     "PanicNullReferenceConstructed",
	LangItemPanicInvalidEnumConstruction:      "PanicInvalidEnumConstruction",
	LangItemPanicCoroutineResumedDrop:         "PanicCoroutineResumedDrop",
	LangItemPanicAsyncFnResumedDrop:           "PanicAsyncFnResumedDrop",
	LangItemPanicAsyncGenFnResumedDrop:        "PanicAsyncGenFnResumedDrop",
	LangItemPanicGenFnNoneDrop:                "PanicGenFnNoneDrop",
	LangItemBeginPanic:                        "BeginPanic",
	LangItemFormatArgument:                    "FormatArgument",
	LangItemFormatArguments:                   "FormatArguments",
	LangItemDropGlue:                          "DropGlue",
	LangItemAllocLayout:                       "AllocLayout",
	LangItemStart:                             "Start",
	LangItemEhPersonality:                     "EhPersonality",
	LangItemCompilerMove:                      "CompilerMove",
	LangItemCompilerCopy:                      "CompilerCopy",
	LangItemOwnedBox:                          "OwnedBox",
	LangItemGlobalAlloc:                       "GlobalAlloc",
	LangItemPhantomData:                       "PhantomData",
	LangItemManuallyDrop:                      "ManuallyDrop",
	LangItemMaybeDangling:                     "MaybeDangling",
	LangItemBikeshedGuaranteedNoDrop:          "BikeshedGuaranteedNoDrop",
	LangItemMaybeUninit:                       "MaybeUninit",
	LangItemTermination:                       "Termination",
	LangItemTry:                               "Try",
	LangItemTuple:                             "Tuple",
	LangItemSliceLen:                          "SliceLen",
	LangItemTryTraitFromResidual:              "TryTraitFromResidual",
	LangItemTryTraitFromOutput:                "TryTraitFromOutput",
	LangItemTryTraitBranch:                    "TryTraitBranch",
	LangItemTryTraitFromYeet:                  "TryTraitFromYeet",
	LangItemResidualIntoTryType:               "ResidualIntoTryType",
	LangItemCoercePointeeValidated:            "CoercePointeeValidated",
	LangItemConstParamTy:                      "ConstParamTy",
	LangItemPoll:                              "Poll",
	LangItemPollReady:                         "PollReady",
	LangItemPollPending:                       "PollPending",
	LangItemAsyncGenReady:                     "AsyncGenReady",
	LangItemAsyncGenPending:                   "AsyncGenPending",
	LangItemAsyncGenFinished:                  "AsyncGenFinished",
	LangItemResumeTy:                          "ResumeTy",
	LangItemGetContext:                        "GetContext",
	LangItemContext:                           "Context",
	LangItemFuturePoll:                        "FuturePoll",
	LangItemAsyncIteratorPollNext:             "AsyncIteratorPollNext",
	LangItemIntoAsyncIterIntoIter:             "IntoAsyncIterIntoIter",
	LangItemOption:                            "Option",
	LangItemOptionSome:                        "OptionSome",
	LangItemOptionNone:                        "OptionNone",
	LangItemResultOk:                          "ResultOk",
	LangItemResultErr:                         "ResultErr",
	LangItemControlFlowContinue:               "ControlFlowContinue",
	LangItemControlFlowBreak:                  "ControlFlowBreak",
	LangItemIntoFutureIntoFuture:              "IntoFutureIntoFuture",
	LangItemIntoIterIntoIter:                  "IntoIterIntoIter",
	LangItemIteratorNext:                      "IteratorNext",
	LangItemPinNewUnchecked:                   "PinNewUnchecked",
	LangItemRangeFrom:                         "RangeFrom",
	LangItemRangeFull:                         "RangeFull",
	LangItemRangeInclusiveStruct:              "RangeInclusiveStruct",
	LangItemRangeInclusiveNew:                 "RangeInclusiveNew",
	LangItemRange:                             "Range",
	LangItemRangeToInclusive:                  "RangeToInclusive",
	LangItemRangeTo:                           "RangeTo",
	LangItemRangeMax:                          "RangeMax",
	LangItemRangeMin:                          "RangeMin",
	LangItemRangeSub:                          "RangeSub",
	LangItemRangeFromCopy:                     "RangeFromCopy",
	LangItemRangeCopy:                         "RangeCopy",
	LangItemRangeInclusiveCopy:                "RangeInclusiveCopy",
	LangItemRangeToInclusiveCopy:              "RangeToInclusiveCopy",
	LangItemString:                            "String",
	LangItemCStr:                              "CStr",
	LangItemContractBuildCheckEnsures:         "ContractBuildCheckEnsures",
	LangItemContractCheckRequires:             "ContractCheckRequires",
	LangItemDefaultTrait4:                     "DefaultTrait4",
	LangItemDefaultTrait3:                     "DefaultTrait3",
	LangItemDefaultTrait2:                     "DefaultTrait2",
	LangItemDefaultTrait1:                     "DefaultTrait1",
	LangItemContractCheckEnsures:              "ContractCheckEnsures",
	LangItemReborrow:                          "Reborrow",
	LangItemCoerceShared:                      "CoerceShared",
	LangItemFieldRepresentingType:             "FieldRepresentingType",
	LangItemField:                             "Field",
	LangItemFieldBase:                         "FieldBase",
	LangItemFieldType:                         "FieldType",
	LangItemFieldOffset:                       "FieldOffset",
	LangItemFrom:                              "From",
	LangItemFromFn:                            "FromFn",
	LangItemFnPtr:                             "FnPtr",
}

// SizedTrait returns the `sized` lang item (rustc sized_trait).
func (l *LangItems) SizedTrait() (base.DefId, bool) { return l.Get(LangItemSized) }

// MetaSizedTrait returns the `meta_sized` lang item (rustc meta_sized_trait).
func (l *LangItems) MetaSizedTrait() (base.DefId, bool) { return l.Get(LangItemMetaSized) }

// PointeeSizedTrait returns the `pointee_sized` lang item (rustc pointee_sized_trait).
func (l *LangItems) PointeeSizedTrait() (base.DefId, bool) { return l.Get(LangItemPointeeSized) }

// UnsizeTrait returns the `unsize` lang item (rustc unsize_trait).
func (l *LangItems) UnsizeTrait() (base.DefId, bool) { return l.Get(LangItemUnsize) }

// AlignConst returns the `mem_align_const` lang item (rustc align_const).
func (l *LangItems) AlignConst() (base.DefId, bool) { return l.Get(LangItemAlignOf) }

// SizeConst returns the `mem_size_const` lang item (rustc size_const).
func (l *LangItems) SizeConst() (base.DefId, bool) { return l.Get(LangItemSizeOf) }

// OffsetOf returns the `offset_of` lang item (rustc offset_of).
func (l *LangItems) OffsetOf() (base.DefId, bool) { return l.Get(LangItemOffsetOf) }

// StructuralPeqTrait returns the `structural_peq` lang item (rustc structural_peq_trait).
func (l *LangItems) StructuralPeqTrait() (base.DefId, bool) { return l.Get(LangItemStructuralPeq) }

// CopyTrait returns the `copy` lang item (rustc copy_trait).
func (l *LangItems) CopyTrait() (base.DefId, bool) { return l.Get(LangItemCopy) }

// CloneTrait returns the `clone` lang item (rustc clone_trait).
func (l *LangItems) CloneTrait() (base.DefId, bool) { return l.Get(LangItemClone) }

// CloneFn returns the `clone_fn` lang item (rustc clone_fn).
func (l *LangItems) CloneFn() (base.DefId, bool) { return l.Get(LangItemCloneFn) }

// CloneFromFn returns the `clone_from_fn` lang item (rustc clone_from_fn).
func (l *LangItems) CloneFromFn() (base.DefId, bool) { return l.Get(LangItemCloneFromFn) }

// UseClonedTrait returns the `use_cloned` lang item (rustc use_cloned_trait).
func (l *LangItems) UseClonedTrait() (base.DefId, bool) { return l.Get(LangItemUseCloned) }

// TrivialCloneTrait returns the `trivial_clone` lang item (rustc trivial_clone_trait).
func (l *LangItems) TrivialCloneTrait() (base.DefId, bool) { return l.Get(LangItemTrivialClone) }

// SyncTrait returns the `sync` lang item (rustc sync_trait).
func (l *LangItems) SyncTrait() (base.DefId, bool) { return l.Get(LangItemSync) }

// DiscriminantKindTrait returns the `discriminant_kind` lang item (rustc discriminant_kind_trait).
func (l *LangItems) DiscriminantKindTrait() (base.DefId, bool) {
	return l.Get(LangItemDiscriminantKind)
}

// DiscriminantType returns the `discriminant_type` lang item (rustc discriminant_type).
func (l *LangItems) DiscriminantType() (base.DefId, bool) { return l.Get(LangItemDiscriminant) }

// PointeeTrait returns the `pointee_trait` lang item (rustc pointee_trait).
func (l *LangItems) PointeeTrait() (base.DefId, bool) { return l.Get(LangItemPointeeTrait) }

// MetadataType returns the `metadata_type` lang item (rustc metadata_type).
func (l *LangItems) MetadataType() (base.DefId, bool) { return l.Get(LangItemMetadata) }

// DynMetadata returns the `dyn_metadata` lang item (rustc dyn_metadata).
func (l *LangItems) DynMetadata() (base.DefId, bool) { return l.Get(LangItemDynMetadata) }

// NonNullTrait returns the `non_null` lang item (rustc non_null_trait).
func (l *LangItems) NonNullTrait() (base.DefId, bool) { return l.Get(LangItemNonNull) }

// FreezeTrait returns the `freeze` lang item (rustc freeze_trait).
func (l *LangItems) FreezeTrait() (base.DefId, bool) { return l.Get(LangItemFreeze) }

// UnsafeUnpinTrait returns the `unsafe_unpin` lang item (rustc unsafe_unpin_trait).
func (l *LangItems) UnsafeUnpinTrait() (base.DefId, bool) { return l.Get(LangItemUnsafeUnpin) }

// FnPtrTrait returns the `fn_ptr_trait` lang item (rustc fn_ptr_trait).
func (l *LangItems) FnPtrTrait() (base.DefId, bool) { return l.Get(LangItemFnPtrTrait) }

// FnPtrAsPtr returns the `fn_ptr_as_ptr` lang item (rustc fn_ptr_as_ptr).
func (l *LangItems) FnPtrAsPtr() (base.DefId, bool) { return l.Get(LangItemFnPtrAsPtr) }

// FnPtrFromPtr returns the `fn_ptr_from_ptr` lang item (rustc fn_ptr_from_ptr).
func (l *LangItems) FnPtrFromPtr() (base.DefId, bool) { return l.Get(LangItemFnPtrFromPtr) }

// Code returns the `code` lang item (rustc code).
func (l *LangItems) Code() (base.DefId, bool) { return l.Get(LangItemCode) }

// DropTrait returns the `drop` lang item (rustc drop_trait).
func (l *LangItems) DropTrait() (base.DefId, bool) { return l.Get(LangItemDrop) }

// ForgetTrait returns the `forget` lang item (rustc forget_trait).
func (l *LangItems) ForgetTrait() (base.DefId, bool) { return l.Get(LangItemForget) }

// DestructTrait returns the `destruct` lang item (rustc destruct_trait).
func (l *LangItems) DestructTrait() (base.DefId, bool) { return l.Get(LangItemDestruct) }

// AsyncDropTrait returns the `async_drop` lang item (rustc async_drop_trait).
func (l *LangItems) AsyncDropTrait() (base.DefId, bool) { return l.Get(LangItemAsyncDrop) }

// AsyncDropInPlaceFn returns the `async_drop_in_place` lang item (rustc async_drop_in_place_fn).
func (l *LangItems) AsyncDropInPlaceFn() (base.DefId, bool) { return l.Get(LangItemAsyncDropInPlace) }

// CoerceUnsizedTrait returns the `coerce_unsized` lang item (rustc coerce_unsized_trait).
func (l *LangItems) CoerceUnsizedTrait() (base.DefId, bool) { return l.Get(LangItemCoerceUnsized) }

// DispatchFromDynTrait returns the `dispatch_from_dyn` lang item (rustc dispatch_from_dyn_trait).
func (l *LangItems) DispatchFromDynTrait() (base.DefId, bool) { return l.Get(LangItemDispatchFromDyn) }

// TryAsDyn returns the `try_as_dyn` lang item (rustc try_as_dyn).
func (l *LangItems) TryAsDyn() (base.DefId, bool) { return l.Get(LangItemTryAsDyn) }

// TransmuteOpts returns the `transmute_opts` lang item (rustc transmute_opts).
func (l *LangItems) TransmuteOpts() (base.DefId, bool) { return l.Get(LangItemTransmuteOpts) }

// TransmuteTrait returns the `transmute_trait` lang item (rustc transmute_trait).
func (l *LangItems) TransmuteTrait() (base.DefId, bool) { return l.Get(LangItemTransmuteTrait) }

// AddTrait returns the `add` lang item (rustc add_trait).
func (l *LangItems) AddTrait() (base.DefId, bool) { return l.Get(LangItemAdd) }

// SubTrait returns the `sub` lang item (rustc sub_trait).
func (l *LangItems) SubTrait() (base.DefId, bool) { return l.Get(LangItemSub) }

// MulTrait returns the `mul` lang item (rustc mul_trait).
func (l *LangItems) MulTrait() (base.DefId, bool) { return l.Get(LangItemMul) }

// DivTrait returns the `div` lang item (rustc div_trait).
func (l *LangItems) DivTrait() (base.DefId, bool) { return l.Get(LangItemDiv) }

// RemTrait returns the `rem` lang item (rustc rem_trait).
func (l *LangItems) RemTrait() (base.DefId, bool) { return l.Get(LangItemRem) }

// NegTrait returns the `neg` lang item (rustc neg_trait).
func (l *LangItems) NegTrait() (base.DefId, bool) { return l.Get(LangItemNeg) }

// NotTrait returns the `not` lang item (rustc not_trait).
func (l *LangItems) NotTrait() (base.DefId, bool) { return l.Get(LangItemNot) }

// BitxorTrait returns the `bitxor` lang item (rustc bitxor_trait).
func (l *LangItems) BitxorTrait() (base.DefId, bool) { return l.Get(LangItemBitXor) }

// BitandTrait returns the `bitand` lang item (rustc bitand_trait).
func (l *LangItems) BitandTrait() (base.DefId, bool) { return l.Get(LangItemBitAnd) }

// BitorTrait returns the `bitor` lang item (rustc bitor_trait).
func (l *LangItems) BitorTrait() (base.DefId, bool) { return l.Get(LangItemBitOr) }

// ShlTrait returns the `shl` lang item (rustc shl_trait).
func (l *LangItems) ShlTrait() (base.DefId, bool) { return l.Get(LangItemShl) }

// ShrTrait returns the `shr` lang item (rustc shr_trait).
func (l *LangItems) ShrTrait() (base.DefId, bool) { return l.Get(LangItemShr) }

// AddAssignTrait returns the `add_assign` lang item (rustc add_assign_trait).
func (l *LangItems) AddAssignTrait() (base.DefId, bool) { return l.Get(LangItemAddAssign) }

// SubAssignTrait returns the `sub_assign` lang item (rustc sub_assign_trait).
func (l *LangItems) SubAssignTrait() (base.DefId, bool) { return l.Get(LangItemSubAssign) }

// MulAssignTrait returns the `mul_assign` lang item (rustc mul_assign_trait).
func (l *LangItems) MulAssignTrait() (base.DefId, bool) { return l.Get(LangItemMulAssign) }

// DivAssignTrait returns the `div_assign` lang item (rustc div_assign_trait).
func (l *LangItems) DivAssignTrait() (base.DefId, bool) { return l.Get(LangItemDivAssign) }

// RemAssignTrait returns the `rem_assign` lang item (rustc rem_assign_trait).
func (l *LangItems) RemAssignTrait() (base.DefId, bool) { return l.Get(LangItemRemAssign) }

// BitxorAssignTrait returns the `bitxor_assign` lang item (rustc bitxor_assign_trait).
func (l *LangItems) BitxorAssignTrait() (base.DefId, bool) { return l.Get(LangItemBitXorAssign) }

// BitandAssignTrait returns the `bitand_assign` lang item (rustc bitand_assign_trait).
func (l *LangItems) BitandAssignTrait() (base.DefId, bool) { return l.Get(LangItemBitAndAssign) }

// BitorAssignTrait returns the `bitor_assign` lang item (rustc bitor_assign_trait).
func (l *LangItems) BitorAssignTrait() (base.DefId, bool) { return l.Get(LangItemBitOrAssign) }

// ShlAssignTrait returns the `shl_assign` lang item (rustc shl_assign_trait).
func (l *LangItems) ShlAssignTrait() (base.DefId, bool) { return l.Get(LangItemShlAssign) }

// ShrAssignTrait returns the `shr_assign` lang item (rustc shr_assign_trait).
func (l *LangItems) ShrAssignTrait() (base.DefId, bool) { return l.Get(LangItemShrAssign) }

// IndexTrait returns the `index` lang item (rustc index_trait).
func (l *LangItems) IndexTrait() (base.DefId, bool) { return l.Get(LangItemIndex) }

// IndexMutTrait returns the `index_mut` lang item (rustc index_mut_trait).
func (l *LangItems) IndexMutTrait() (base.DefId, bool) { return l.Get(LangItemIndexMut) }

// UnsafeCellType returns the `unsafe_cell` lang item (rustc unsafe_cell_type).
func (l *LangItems) UnsafeCellType() (base.DefId, bool) { return l.Get(LangItemUnsafeCell) }

// CovariantUnsafeCellType returns the `covariant_unsafe_cell` lang item (rustc covariant_unsafe_cell_type).
func (l *LangItems) CovariantUnsafeCellType() (base.DefId, bool) {
	return l.Get(LangItemCovariantUnsafeCell)
}

// UnsafePinnedType returns the `unsafe_pinned` lang item (rustc unsafe_pinned_type).
func (l *LangItems) UnsafePinnedType() (base.DefId, bool) { return l.Get(LangItemUnsafePinned) }

// VaArgSafe returns the `va_arg_safe` lang item (rustc va_arg_safe).
func (l *LangItems) VaArgSafe() (base.DefId, bool) { return l.Get(LangItemVaArgSafe) }

// VaList returns the `va_list` lang item (rustc va_list).
func (l *LangItems) VaList() (base.DefId, bool) { return l.Get(LangItemVaList) }

// Complex returns the `complex` lang item (rustc complex).
func (l *LangItems) Complex() (base.DefId, bool) { return l.Get(LangItemComplex) }

// Ppcf128 returns the `ppcf128` lang item (rustc ppcf128).
func (l *LangItems) Ppcf128() (base.DefId, bool) { return l.Get(LangItemPpcF128) }

// DerefTrait returns the `deref` lang item (rustc deref_trait).
func (l *LangItems) DerefTrait() (base.DefId, bool) { return l.Get(LangItemDeref) }

// DerefMutTrait returns the `deref_mut` lang item (rustc deref_mut_trait).
func (l *LangItems) DerefMutTrait() (base.DefId, bool) { return l.Get(LangItemDerefMut) }

// DerefPureTrait returns the `deref_pure` lang item (rustc deref_pure_trait).
func (l *LangItems) DerefPureTrait() (base.DefId, bool) { return l.Get(LangItemDerefPure) }

// DerefTarget returns the `deref_target` lang item (rustc deref_target).
func (l *LangItems) DerefTarget() (base.DefId, bool) { return l.Get(LangItemDerefTarget) }

// ReceiverTrait returns the `receiver` lang item (rustc receiver_trait).
func (l *LangItems) ReceiverTrait() (base.DefId, bool) { return l.Get(LangItemReceiver) }

// ReceiverTarget returns the `receiver_target` lang item (rustc receiver_target).
func (l *LangItems) ReceiverTarget() (base.DefId, bool) { return l.Get(LangItemReceiverTarget) }

// LegacyReceiverTrait returns the `legacy_receiver` lang item (rustc legacy_receiver_trait).
func (l *LangItems) LegacyReceiverTrait() (base.DefId, bool) { return l.Get(LangItemLegacyReceiver) }

// FnTrait returns the `fn` lang item (rustc fn_trait).
func (l *LangItems) FnTrait() (base.DefId, bool) { return l.Get(LangItemFn) }

// FnMutTrait returns the `fn_mut` lang item (rustc fn_mut_trait).
func (l *LangItems) FnMutTrait() (base.DefId, bool) { return l.Get(LangItemFnMut) }

// FnOnceTrait returns the `fn_once` lang item (rustc fn_once_trait).
func (l *LangItems) FnOnceTrait() (base.DefId, bool) { return l.Get(LangItemFnOnce) }

// FnStaticTrait returns the `fn_static` lang item (rustc fn_static_trait).
func (l *LangItems) FnStaticTrait() (base.DefId, bool) { return l.Get(LangItemFnStatic) }

// AsyncFnTrait returns the `async_fn` lang item (rustc async_fn_trait).
func (l *LangItems) AsyncFnTrait() (base.DefId, bool) { return l.Get(LangItemAsyncFn) }

// AsyncFnMutTrait returns the `async_fn_mut` lang item (rustc async_fn_mut_trait).
func (l *LangItems) AsyncFnMutTrait() (base.DefId, bool) { return l.Get(LangItemAsyncFnMut) }

// AsyncFnOnceTrait returns the `async_fn_once` lang item (rustc async_fn_once_trait).
func (l *LangItems) AsyncFnOnceTrait() (base.DefId, bool) { return l.Get(LangItemAsyncFnOnce) }

// AsyncFnOnceOutput returns the `async_fn_once_output` lang item (rustc async_fn_once_output).
func (l *LangItems) AsyncFnOnceOutput() (base.DefId, bool) { return l.Get(LangItemAsyncFnOnceOutput) }

// CallOnceFuture returns the `call_once_future` lang item (rustc call_once_future).
func (l *LangItems) CallOnceFuture() (base.DefId, bool) { return l.Get(LangItemCallOnceFuture) }

// CallRefFuture returns the `call_ref_future` lang item (rustc call_ref_future).
func (l *LangItems) CallRefFuture() (base.DefId, bool) { return l.Get(LangItemCallRefFuture) }

// AsyncFnKindHelper returns the `async_fn_kind_helper` lang item (rustc async_fn_kind_helper).
func (l *LangItems) AsyncFnKindHelper() (base.DefId, bool) { return l.Get(LangItemAsyncFnKindHelper) }

// AsyncFnKindUpvars returns the `async_fn_kind_upvars` lang item (rustc async_fn_kind_upvars).
func (l *LangItems) AsyncFnKindUpvars() (base.DefId, bool) { return l.Get(LangItemAsyncFnKindUpvars) }

// FnOnceOutput returns the `fn_once_output` lang item (rustc fn_once_output).
func (l *LangItems) FnOnceOutput() (base.DefId, bool) { return l.Get(LangItemFnOnceOutput) }

// IteratorTrait returns the `iterator` lang item (rustc iterator_trait).
func (l *LangItems) IteratorTrait() (base.DefId, bool) { return l.Get(LangItemIterator) }

// FusedIteratorTrait returns the `fused_iterator` lang item (rustc fused_iterator_trait).
func (l *LangItems) FusedIteratorTrait() (base.DefId, bool) { return l.Get(LangItemFusedIterator) }

// FutureTrait returns the `future_trait` lang item (rustc future_trait).
func (l *LangItems) FutureTrait() (base.DefId, bool) { return l.Get(LangItemFuture) }

// FutureOutput returns the `future_output` lang item (rustc future_output).
func (l *LangItems) FutureOutput() (base.DefId, bool) { return l.Get(LangItemFutureOutput) }

// AsyncIteratorTrait returns the `async_iterator` lang item (rustc async_iterator_trait).
func (l *LangItems) AsyncIteratorTrait() (base.DefId, bool) { return l.Get(LangItemAsyncIterator) }

// CoroutineState returns the `coroutine_state` lang item (rustc coroutine_state).
func (l *LangItems) CoroutineState() (base.DefId, bool) { return l.Get(LangItemCoroutineState) }

// CoroutineTrait returns the `coroutine` lang item (rustc coroutine_trait).
func (l *LangItems) CoroutineTrait() (base.DefId, bool) { return l.Get(LangItemCoroutine) }

// CoroutineReturn returns the `coroutine_return` lang item (rustc coroutine_return).
func (l *LangItems) CoroutineReturn() (base.DefId, bool) { return l.Get(LangItemCoroutineReturn) }

// CoroutineYield returns the `coroutine_yield` lang item (rustc coroutine_yield).
func (l *LangItems) CoroutineYield() (base.DefId, bool) { return l.Get(LangItemCoroutineYield) }

// CoroutineResume returns the `coroutine_resume` lang item (rustc coroutine_resume).
func (l *LangItems) CoroutineResume() (base.DefId, bool) { return l.Get(LangItemCoroutineResume) }

// UnpinTrait returns the `unpin` lang item (rustc unpin_trait).
func (l *LangItems) UnpinTrait() (base.DefId, bool) { return l.Get(LangItemUnpin) }

// PinType returns the `pin` lang item (rustc pin_type).
func (l *LangItems) PinType() (base.DefId, bool) { return l.Get(LangItemPin) }

// OrderingEnum returns the `Ordering` lang item (rustc ordering_enum).
func (l *LangItems) OrderingEnum() (base.DefId, bool) { return l.Get(LangItemOrderingEnum) }

// EqTrait returns the `eq` lang item (rustc eq_trait).
func (l *LangItems) EqTrait() (base.DefId, bool) { return l.Get(LangItemPartialEq) }

// PartialOrdTrait returns the `partial_ord` lang item (rustc partial_ord_trait).
func (l *LangItems) PartialOrdTrait() (base.DefId, bool) { return l.Get(LangItemPartialOrd) }

// CVoid returns the `c_void` lang item (rustc c_void).
func (l *LangItems) CVoid() (base.DefId, bool) { return l.Get(LangItemCVoid) }

// F16b returns the `f16b` lang item (rustc f16b).
func (l *LangItems) F16b() (base.DefId, bool) { return l.Get(LangItemF16B) }

// TypeStruct returns the `type_info` lang item (rustc type_struct).
func (l *LangItems) TypeStruct() (base.DefId, bool) { return l.Get(LangItemType) }

// TypeGeneric returns the `type_info_generic` lang item (rustc type_generic).
func (l *LangItems) TypeGeneric() (base.DefId, bool) { return l.Get(LangItemTypeGeneric) }

// TypeId returns the `type_id` lang item (rustc type_id).
func (l *LangItems) TypeId() (base.DefId, bool) { return l.Get(LangItemTypeId) }

// PanicFn returns the `panic` lang item (rustc panic_fn).
func (l *LangItems) PanicFn() (base.DefId, bool) { return l.Get(LangItemPanic) }

// PanicNounwind returns the `panic_nounwind` lang item (rustc panic_nounwind).
func (l *LangItems) PanicNounwind() (base.DefId, bool) { return l.Get(LangItemPanicNounwind) }

// PanicFmt returns the `panic_fmt` lang item (rustc panic_fmt).
func (l *LangItems) PanicFmt() (base.DefId, bool) { return l.Get(LangItemPanicFmt) }

// PanicDisplay returns the `panic_display` lang item (rustc panic_display).
func (l *LangItems) PanicDisplay() (base.DefId, bool) { return l.Get(LangItemPanicDisplay) }

// ConstPanicFmt returns the `const_panic_fmt` lang item (rustc const_panic_fmt).
func (l *LangItems) ConstPanicFmt() (base.DefId, bool) { return l.Get(LangItemConstPanicFmt) }

// PanicBoundsCheckFn returns the `panic_bounds_check` lang item (rustc panic_bounds_check_fn).
func (l *LangItems) PanicBoundsCheckFn() (base.DefId, bool) { return l.Get(LangItemPanicBoundsCheck) }

// PanicMisalignedPointerDereferenceFn returns the `panic_misaligned_pointer_dereference` lang item (rustc panic_misaligned_pointer_dereference_fn).
func (l *LangItems) PanicMisalignedPointerDereferenceFn() (base.DefId, bool) {
	return l.Get(LangItemPanicMisalignedPointerDereference)
}

// PanicInfo returns the `panic_info` lang item (rustc panic_info).
func (l *LangItems) PanicInfo() (base.DefId, bool) { return l.Get(LangItemPanicInfo) }

// PanicLocation returns the `panic_location` lang item (rustc panic_location).
func (l *LangItems) PanicLocation() (base.DefId, bool) { return l.Get(LangItemPanicLocation) }

// PanicImpl returns the `panic_impl` lang item (rustc panic_impl).
func (l *LangItems) PanicImpl() (base.DefId, bool) { return l.Get(LangItemPanicImpl) }

// PanicCannotUnwind returns the `panic_cannot_unwind` lang item (rustc panic_cannot_unwind).
func (l *LangItems) PanicCannotUnwind() (base.DefId, bool) { return l.Get(LangItemPanicCannotUnwind) }

// PanicInCleanup returns the `panic_in_cleanup` lang item (rustc panic_in_cleanup).
func (l *LangItems) PanicInCleanup() (base.DefId, bool) { return l.Get(LangItemPanicInCleanup) }

// PanicConstAddOverflow returns the `panic_const_add_overflow` lang item (rustc panic_const_add_overflow).
func (l *LangItems) PanicConstAddOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicAddOverflow)
}

// PanicConstSubOverflow returns the `panic_const_sub_overflow` lang item (rustc panic_const_sub_overflow).
func (l *LangItems) PanicConstSubOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicSubOverflow)
}

// PanicConstMulOverflow returns the `panic_const_mul_overflow` lang item (rustc panic_const_mul_overflow).
func (l *LangItems) PanicConstMulOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicMulOverflow)
}

// PanicConstDivOverflow returns the `panic_const_div_overflow` lang item (rustc panic_const_div_overflow).
func (l *LangItems) PanicConstDivOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicDivOverflow)
}

// PanicConstRemOverflow returns the `panic_const_rem_overflow` lang item (rustc panic_const_rem_overflow).
func (l *LangItems) PanicConstRemOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicRemOverflow)
}

// PanicConstNegOverflow returns the `panic_const_neg_overflow` lang item (rustc panic_const_neg_overflow).
func (l *LangItems) PanicConstNegOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicNegOverflow)
}

// PanicConstShrOverflow returns the `panic_const_shr_overflow` lang item (rustc panic_const_shr_overflow).
func (l *LangItems) PanicConstShrOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicShrOverflow)
}

// PanicConstShlOverflow returns the `panic_const_shl_overflow` lang item (rustc panic_const_shl_overflow).
func (l *LangItems) PanicConstShlOverflow() (base.DefId, bool) {
	return l.Get(LangItemPanicShlOverflow)
}

// PanicConstDivByZero returns the `panic_const_div_by_zero` lang item (rustc panic_const_div_by_zero).
func (l *LangItems) PanicConstDivByZero() (base.DefId, bool) { return l.Get(LangItemPanicDivZero) }

// PanicConstRemByZero returns the `panic_const_rem_by_zero` lang item (rustc panic_const_rem_by_zero).
func (l *LangItems) PanicConstRemByZero() (base.DefId, bool) { return l.Get(LangItemPanicRemZero) }

// PanicConstCoroutineResumed returns the `panic_const_coroutine_resumed` lang item (rustc panic_const_coroutine_resumed).
func (l *LangItems) PanicConstCoroutineResumed() (base.DefId, bool) {
	return l.Get(LangItemPanicCoroutineResumed)
}

// PanicConstAsyncFnResumed returns the `panic_const_async_fn_resumed` lang item (rustc panic_const_async_fn_resumed).
func (l *LangItems) PanicConstAsyncFnResumed() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncFnResumed)
}

// PanicConstAsyncGenFnResumed returns the `panic_const_async_gen_fn_resumed` lang item (rustc panic_const_async_gen_fn_resumed).
func (l *LangItems) PanicConstAsyncGenFnResumed() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncGenFnResumed)
}

// PanicConstGenFnNone returns the `panic_const_gen_fn_none` lang item (rustc panic_const_gen_fn_none).
func (l *LangItems) PanicConstGenFnNone() (base.DefId, bool) { return l.Get(LangItemPanicGenFnNone) }

// PanicConstCoroutineResumedPanic returns the `panic_const_coroutine_resumed_panic` lang item (rustc panic_const_coroutine_resumed_panic).
func (l *LangItems) PanicConstCoroutineResumedPanic() (base.DefId, bool) {
	return l.Get(LangItemPanicCoroutineResumedPanic)
}

// PanicConstAsyncFnResumedPanic returns the `panic_const_async_fn_resumed_panic` lang item (rustc panic_const_async_fn_resumed_panic).
func (l *LangItems) PanicConstAsyncFnResumedPanic() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncFnResumedPanic)
}

// PanicConstAsyncGenFnResumedPanic returns the `panic_const_async_gen_fn_resumed_panic` lang item (rustc panic_const_async_gen_fn_resumed_panic).
func (l *LangItems) PanicConstAsyncGenFnResumedPanic() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncGenFnResumedPanic)
}

// PanicConstGenFnNonePanic returns the `panic_const_gen_fn_none_panic` lang item (rustc panic_const_gen_fn_none_panic).
func (l *LangItems) PanicConstGenFnNonePanic() (base.DefId, bool) {
	return l.Get(LangItemPanicGenFnNonePanic)
}

// PanicNullPointerDereference returns the `panic_null_pointer_dereference` lang item (rustc panic_null_pointer_dereference).
func (l *LangItems) PanicNullPointerDereference() (base.DefId, bool) {
	return l.Get(LangItemPanicNullPointerDereference)
}

// PanicNullReferenceConstructed returns the `panic_null_reference_constructed` lang item (rustc panic_null_reference_constructed).
func (l *LangItems) PanicNullReferenceConstructed() (base.DefId, bool) {
	return l.Get(LangItemPanicNullReferenceConstructed)
}

// PanicInvalidEnumConstruction returns the `panic_invalid_enum_construction` lang item (rustc panic_invalid_enum_construction).
func (l *LangItems) PanicInvalidEnumConstruction() (base.DefId, bool) {
	return l.Get(LangItemPanicInvalidEnumConstruction)
}

// PanicConstCoroutineResumedDrop returns the `panic_const_coroutine_resumed_drop` lang item (rustc panic_const_coroutine_resumed_drop).
func (l *LangItems) PanicConstCoroutineResumedDrop() (base.DefId, bool) {
	return l.Get(LangItemPanicCoroutineResumedDrop)
}

// PanicConstAsyncFnResumedDrop returns the `panic_const_async_fn_resumed_drop` lang item (rustc panic_const_async_fn_resumed_drop).
func (l *LangItems) PanicConstAsyncFnResumedDrop() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncFnResumedDrop)
}

// PanicConstAsyncGenFnResumedDrop returns the `panic_const_async_gen_fn_resumed_drop` lang item (rustc panic_const_async_gen_fn_resumed_drop).
func (l *LangItems) PanicConstAsyncGenFnResumedDrop() (base.DefId, bool) {
	return l.Get(LangItemPanicAsyncGenFnResumedDrop)
}

// PanicConstGenFnNoneDrop returns the `panic_const_gen_fn_none_drop` lang item (rustc panic_const_gen_fn_none_drop).
func (l *LangItems) PanicConstGenFnNoneDrop() (base.DefId, bool) {
	return l.Get(LangItemPanicGenFnNoneDrop)
}

// BeginPanicFn returns the `begin_panic` lang item (rustc begin_panic_fn).
func (l *LangItems) BeginPanicFn() (base.DefId, bool) { return l.Get(LangItemBeginPanic) }

// FormatArgument returns the `format_argument` lang item (rustc format_argument).
func (l *LangItems) FormatArgument() (base.DefId, bool) { return l.Get(LangItemFormatArgument) }

// FormatArguments returns the `format_arguments` lang item (rustc format_arguments).
func (l *LangItems) FormatArguments() (base.DefId, bool) { return l.Get(LangItemFormatArguments) }

// DropGlueFn returns the `drop_glue` lang item (rustc drop_glue_fn).
func (l *LangItems) DropGlueFn() (base.DefId, bool) { return l.Get(LangItemDropGlue) }

// AllocLayout returns the `alloc_layout` lang item (rustc alloc_layout).
func (l *LangItems) AllocLayout() (base.DefId, bool) { return l.Get(LangItemAllocLayout) }

// StartFn returns the `start` lang item (rustc start_fn).
func (l *LangItems) StartFn() (base.DefId, bool) { return l.Get(LangItemStart) }

// EhPersonality returns the `eh_personality` lang item (rustc eh_personality).
func (l *LangItems) EhPersonality() (base.DefId, bool) { return l.Get(LangItemEhPersonality) }

// CompilerMoveFn returns the `compiler_move` lang item (rustc compiler_move_fn).
func (l *LangItems) CompilerMoveFn() (base.DefId, bool) { return l.Get(LangItemCompilerMove) }

// CompilerCopyFn returns the `compiler_copy` lang item (rustc compiler_copy_fn).
func (l *LangItems) CompilerCopyFn() (base.DefId, bool) { return l.Get(LangItemCompilerCopy) }

// OwnedBox returns the `owned_box` lang item (rustc owned_box).
func (l *LangItems) OwnedBox() (base.DefId, bool) { return l.Get(LangItemOwnedBox) }

// GlobalAllocTy returns the `global_alloc_ty` lang item (rustc global_alloc_ty).
func (l *LangItems) GlobalAllocTy() (base.DefId, bool) { return l.Get(LangItemGlobalAlloc) }

// PhantomData returns the `phantom_data` lang item (rustc phantom_data).
func (l *LangItems) PhantomData() (base.DefId, bool) { return l.Get(LangItemPhantomData) }

// ManuallyDrop returns the `manually_drop` lang item (rustc manually_drop).
func (l *LangItems) ManuallyDrop() (base.DefId, bool) { return l.Get(LangItemManuallyDrop) }

// MaybeDangling returns the `maybe_dangling` lang item (rustc maybe_dangling).
func (l *LangItems) MaybeDangling() (base.DefId, bool) { return l.Get(LangItemMaybeDangling) }

// BikeshedGuaranteedNoDrop returns the `bikeshed_guaranteed_no_drop` lang item (rustc bikeshed_guaranteed_no_drop).
func (l *LangItems) BikeshedGuaranteedNoDrop() (base.DefId, bool) {
	return l.Get(LangItemBikeshedGuaranteedNoDrop)
}

// MaybeUninit returns the `maybe_uninit` lang item (rustc maybe_uninit).
func (l *LangItems) MaybeUninit() (base.DefId, bool) { return l.Get(LangItemMaybeUninit) }

// Termination returns the `termination` lang item (rustc termination).
func (l *LangItems) Termination() (base.DefId, bool) { return l.Get(LangItemTermination) }

// TryTrait returns the `Try` lang item (rustc try_trait).
func (l *LangItems) TryTrait() (base.DefId, bool) { return l.Get(LangItemTry) }

// TupleTrait returns the `tuple_trait` lang item (rustc tuple_trait).
func (l *LangItems) TupleTrait() (base.DefId, bool) { return l.Get(LangItemTuple) }

// SliceLenFn returns the `slice_len_fn` lang item (rustc slice_len_fn).
func (l *LangItems) SliceLenFn() (base.DefId, bool) { return l.Get(LangItemSliceLen) }

// FromResidualFn returns the `from_residual` lang item (rustc from_residual_fn).
func (l *LangItems) FromResidualFn() (base.DefId, bool) { return l.Get(LangItemTryTraitFromResidual) }

// FromOutputFn returns the `from_output` lang item (rustc from_output_fn).
func (l *LangItems) FromOutputFn() (base.DefId, bool) { return l.Get(LangItemTryTraitFromOutput) }

// BranchFn returns the `branch` lang item (rustc branch_fn).
func (l *LangItems) BranchFn() (base.DefId, bool) { return l.Get(LangItemTryTraitBranch) }

// FromYeetFn returns the `from_yeet` lang item (rustc from_yeet_fn).
func (l *LangItems) FromYeetFn() (base.DefId, bool) { return l.Get(LangItemTryTraitFromYeet) }

// IntoTryTypeFn returns the `into_try_type` lang item (rustc into_try_type_fn).
func (l *LangItems) IntoTryTypeFn() (base.DefId, bool) { return l.Get(LangItemResidualIntoTryType) }

// CoercePointeeValidatedTrait returns the `coerce_pointee_validated` lang item (rustc coerce_pointee_validated_trait).
func (l *LangItems) CoercePointeeValidatedTrait() (base.DefId, bool) {
	return l.Get(LangItemCoercePointeeValidated)
}

// ConstParamTyTrait returns the `const_param_ty` lang item (rustc const_param_ty_trait).
func (l *LangItems) ConstParamTyTrait() (base.DefId, bool) { return l.Get(LangItemConstParamTy) }

// Poll returns the `Poll` lang item (rustc poll).
func (l *LangItems) Poll() (base.DefId, bool) { return l.Get(LangItemPoll) }

// PollReadyVariant returns the `Ready` lang item (rustc poll_ready_variant).
func (l *LangItems) PollReadyVariant() (base.DefId, bool) { return l.Get(LangItemPollReady) }

// PollPendingVariant returns the `Pending` lang item (rustc poll_pending_variant).
func (l *LangItems) PollPendingVariant() (base.DefId, bool) { return l.Get(LangItemPollPending) }

// AsyncGenReady returns the `AsyncGenReady` lang item (rustc async_gen_ready).
func (l *LangItems) AsyncGenReady() (base.DefId, bool) { return l.Get(LangItemAsyncGenReady) }

// AsyncGenPending returns the `AsyncGenPending` lang item (rustc async_gen_pending).
func (l *LangItems) AsyncGenPending() (base.DefId, bool) { return l.Get(LangItemAsyncGenPending) }

// AsyncGenFinished returns the `AsyncGenFinished` lang item (rustc async_gen_finished).
func (l *LangItems) AsyncGenFinished() (base.DefId, bool) { return l.Get(LangItemAsyncGenFinished) }

// ResumeTy returns the `ResumeTy` lang item (rustc resume_ty).
func (l *LangItems) ResumeTy() (base.DefId, bool) { return l.Get(LangItemResumeTy) }

// GetContextFn returns the `get_context` lang item (rustc get_context_fn).
func (l *LangItems) GetContextFn() (base.DefId, bool) { return l.Get(LangItemGetContext) }

// Context returns the `Context` lang item (rustc context).
func (l *LangItems) Context() (base.DefId, bool) { return l.Get(LangItemContext) }

// FuturePollFn returns the `poll` lang item (rustc future_poll_fn).
func (l *LangItems) FuturePollFn() (base.DefId, bool) { return l.Get(LangItemFuturePoll) }

// AsyncIteratorPollNext returns the `async_iterator_poll_next` lang item (rustc async_iterator_poll_next).
func (l *LangItems) AsyncIteratorPollNext() (base.DefId, bool) {
	return l.Get(LangItemAsyncIteratorPollNext)
}

// IntoAsyncIterIntoIter returns the `into_async_iter_into_iter` lang item (rustc into_async_iter_into_iter).
func (l *LangItems) IntoAsyncIterIntoIter() (base.DefId, bool) {
	return l.Get(LangItemIntoAsyncIterIntoIter)
}

// OptionType returns the `Option` lang item (rustc option_type).
func (l *LangItems) OptionType() (base.DefId, bool) { return l.Get(LangItemOption) }

// OptionSomeVariant returns the `Some` lang item (rustc option_some_variant).
func (l *LangItems) OptionSomeVariant() (base.DefId, bool) { return l.Get(LangItemOptionSome) }

// OptionNoneVariant returns the `None` lang item (rustc option_none_variant).
func (l *LangItems) OptionNoneVariant() (base.DefId, bool) { return l.Get(LangItemOptionNone) }

// ResultOkVariant returns the `Ok` lang item (rustc result_ok_variant).
func (l *LangItems) ResultOkVariant() (base.DefId, bool) { return l.Get(LangItemResultOk) }

// ResultErrVariant returns the `Err` lang item (rustc result_err_variant).
func (l *LangItems) ResultErrVariant() (base.DefId, bool) { return l.Get(LangItemResultErr) }

// CfContinueVariant returns the `Continue` lang item (rustc cf_continue_variant).
func (l *LangItems) CfContinueVariant() (base.DefId, bool) { return l.Get(LangItemControlFlowContinue) }

// CfBreakVariant returns the `Break` lang item (rustc cf_break_variant).
func (l *LangItems) CfBreakVariant() (base.DefId, bool) { return l.Get(LangItemControlFlowBreak) }

// IntoFutureFn returns the `into_future` lang item (rustc into_future_fn).
func (l *LangItems) IntoFutureFn() (base.DefId, bool) { return l.Get(LangItemIntoFutureIntoFuture) }

// IntoIterFn returns the `into_iter` lang item (rustc into_iter_fn).
func (l *LangItems) IntoIterFn() (base.DefId, bool) { return l.Get(LangItemIntoIterIntoIter) }

// NextFn returns the `next` lang item (rustc next_fn).
func (l *LangItems) NextFn() (base.DefId, bool) { return l.Get(LangItemIteratorNext) }

// NewUncheckedFn returns the `new_unchecked` lang item (rustc new_unchecked_fn).
func (l *LangItems) NewUncheckedFn() (base.DefId, bool) { return l.Get(LangItemPinNewUnchecked) }

// RangeFromStruct returns the `RangeFrom` lang item (rustc range_from_struct).
func (l *LangItems) RangeFromStruct() (base.DefId, bool) { return l.Get(LangItemRangeFrom) }

// RangeFullStruct returns the `RangeFull` lang item (rustc range_full_struct).
func (l *LangItems) RangeFullStruct() (base.DefId, bool) { return l.Get(LangItemRangeFull) }

// RangeInclusiveStruct returns the `RangeInclusive` lang item (rustc range_inclusive_struct).
func (l *LangItems) RangeInclusiveStruct() (base.DefId, bool) {
	return l.Get(LangItemRangeInclusiveStruct)
}

// RangeInclusiveNewMethod returns the `range_inclusive_new` lang item (rustc range_inclusive_new_method).
func (l *LangItems) RangeInclusiveNewMethod() (base.DefId, bool) {
	return l.Get(LangItemRangeInclusiveNew)
}

// RangeStruct returns the `Range` lang item (rustc range_struct).
func (l *LangItems) RangeStruct() (base.DefId, bool) { return l.Get(LangItemRange) }

// RangeToInclusiveStruct returns the `RangeToInclusive` lang item (rustc range_to_inclusive_struct).
func (l *LangItems) RangeToInclusiveStruct() (base.DefId, bool) {
	return l.Get(LangItemRangeToInclusive)
}

// RangeToStruct returns the `RangeTo` lang item (rustc range_to_struct).
func (l *LangItems) RangeToStruct() (base.DefId, bool) { return l.Get(LangItemRangeTo) }

// RangeMax returns the `RangeMax` lang item (rustc range_max).
func (l *LangItems) RangeMax() (base.DefId, bool) { return l.Get(LangItemRangeMax) }

// RangeMin returns the `RangeMin` lang item (rustc range_min).
func (l *LangItems) RangeMin() (base.DefId, bool) { return l.Get(LangItemRangeMin) }

// RangeSub returns the `RangeSub` lang item (rustc range_sub).
func (l *LangItems) RangeSub() (base.DefId, bool) { return l.Get(LangItemRangeSub) }

// RangeFromCopyStruct returns the `RangeFromCopy` lang item (rustc range_from_copy_struct).
func (l *LangItems) RangeFromCopyStruct() (base.DefId, bool) { return l.Get(LangItemRangeFromCopy) }

// RangeCopyStruct returns the `RangeCopy` lang item (rustc range_copy_struct).
func (l *LangItems) RangeCopyStruct() (base.DefId, bool) { return l.Get(LangItemRangeCopy) }

// RangeInclusiveCopyStruct returns the `RangeInclusiveCopy` lang item (rustc range_inclusive_copy_struct).
func (l *LangItems) RangeInclusiveCopyStruct() (base.DefId, bool) {
	return l.Get(LangItemRangeInclusiveCopy)
}

// RangeToInclusiveCopyStruct returns the `RangeToInclusiveCopy` lang item (rustc range_to_inclusive_copy_struct).
func (l *LangItems) RangeToInclusiveCopyStruct() (base.DefId, bool) {
	return l.Get(LangItemRangeToInclusiveCopy)
}

// String returns the `String` lang item (rustc string).
func (l *LangItems) String() (base.DefId, bool) { return l.Get(LangItemString) }

// CStr returns the `CStr` lang item (rustc c_str).
func (l *LangItems) CStr() (base.DefId, bool) { return l.Get(LangItemCStr) }

// ContractBuildCheckEnsuresFn returns the `contract_build_check_ensures` lang item (rustc contract_build_check_ensures_fn).
func (l *LangItems) ContractBuildCheckEnsuresFn() (base.DefId, bool) {
	return l.Get(LangItemContractBuildCheckEnsures)
}

// ContractCheckRequiresFn returns the `contract_check_requires` lang item (rustc contract_check_requires_fn).
func (l *LangItems) ContractCheckRequiresFn() (base.DefId, bool) {
	return l.Get(LangItemContractCheckRequires)
}

// DefaultTrait4Trait returns the `default_trait4` lang item (rustc default_trait4_trait).
func (l *LangItems) DefaultTrait4Trait() (base.DefId, bool) { return l.Get(LangItemDefaultTrait4) }

// DefaultTrait3Trait returns the `default_trait3` lang item (rustc default_trait3_trait).
func (l *LangItems) DefaultTrait3Trait() (base.DefId, bool) { return l.Get(LangItemDefaultTrait3) }

// DefaultTrait2Trait returns the `default_trait2` lang item (rustc default_trait2_trait).
func (l *LangItems) DefaultTrait2Trait() (base.DefId, bool) { return l.Get(LangItemDefaultTrait2) }

// DefaultTrait1Trait returns the `default_trait1` lang item (rustc default_trait1_trait).
func (l *LangItems) DefaultTrait1Trait() (base.DefId, bool) { return l.Get(LangItemDefaultTrait1) }

// ContractCheckEnsuresFn returns the `contract_check_ensures` lang item (rustc contract_check_ensures_fn).
func (l *LangItems) ContractCheckEnsuresFn() (base.DefId, bool) {
	return l.Get(LangItemContractCheckEnsures)
}

// Reborrow returns the `reborrow` lang item (rustc reborrow).
func (l *LangItems) Reborrow() (base.DefId, bool) { return l.Get(LangItemReborrow) }

// CoerceShared returns the `coerce_shared` lang item (rustc coerce_shared).
func (l *LangItems) CoerceShared() (base.DefId, bool) { return l.Get(LangItemCoerceShared) }

// FieldRepresentingType returns the `field_representing_type` lang item (rustc field_representing_type).
func (l *LangItems) FieldRepresentingType() (base.DefId, bool) {
	return l.Get(LangItemFieldRepresentingType)
}

// Field returns the `field` lang item (rustc field).
func (l *LangItems) Field() (base.DefId, bool) { return l.Get(LangItemField) }

// FieldBase returns the `field_base` lang item (rustc field_base).
func (l *LangItems) FieldBase() (base.DefId, bool) { return l.Get(LangItemFieldBase) }

// FieldType returns the `field_type` lang item (rustc field_type).
func (l *LangItems) FieldType() (base.DefId, bool) { return l.Get(LangItemFieldType) }

// FieldOffset returns the `field_offset` lang item (rustc field_offset).
func (l *LangItems) FieldOffset() (base.DefId, bool) { return l.Get(LangItemFieldOffset) }

// FromTrait returns the `From` lang item (rustc from_trait).
func (l *LangItems) FromTrait() (base.DefId, bool) { return l.Get(LangItemFrom) }

// FromFn returns the `from` lang item (rustc from_fn).
func (l *LangItems) FromFn() (base.DefId, bool) { return l.Get(LangItemFromFn) }

// FnPtr returns the `FnPtr` lang item (rustc fn_ptr).
func (l *LangItems) FnPtr() (base.DefId, bool) { return l.Get(LangItemFnPtr) }
