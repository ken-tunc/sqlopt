import Query
import Nulls
import Injection
/-! The theorems that SPEC.md relies on. CI compares the output with
axioms.expected: a `sorry` or a new axiom fails the build. -/
#print axioms Spec.required_holds
#print axioms Spec.no_permission_no_row
#print axioms Spec.fewer_le
#print axioms Spec.forget_permission
#print axioms Spec.forget_name
#print axioms Spec.text_means_template
#print axioms Spec.aliases_defined
#print axioms Spec.picks_in_order
#print axioms Spec.order_total
#print axioms Spec.placeholders_ok
#print axioms Whole.Query.same_result
#print axioms Whole.Query.isolated
#print axioms Whole.Query.forget
#print axioms Whole.forget_kept
#print axioms Whole.fewer_without
#print axioms Nulls.Query.never_null
#print axioms Nulls.From.filled
#print axioms Nulls.flagged_for_a_reason
#print axioms Injection.same_text
#print axioms Injection.known_texts
#print axioms Injection.only_placeholders
#print axioms Injection.not_injectable
