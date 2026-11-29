import LeanGo.Validate
import LeanGo.Validate.Meta
import LeanGo.Validate.Command

/-! A hand-written IR function that returns only on some inputs, and the
per-case outcome of the witness step of `#lean_go_validate`.

`Handwritten/zero.ir.json` has one function `Examples.ZeroOnly.zeroOnly` of
type `UInt32 → UInt32`: it compares its argument with 0, returns the argument
on equality and otherwise calls itself with the same argument, so it returns
for input 0 and for no other input. It validates against the identity (its
recursive call is answered by the specification), and its explicit theorem
holds. The witness step tries the generated inputs 0, 1, 2^32 − 1 and
0xA5C35A3C: the case for 0 is `checked` (`witness_0_0`), the other cases are
refuted by the kernel (`nonwitness_0_1` … `nonwitness_0_3`), so the root's
witnesses are `failed`. The `expect failed` clause and the two `example`s
below fail the build if any of this changes. -/

namespace Examples.ZeroOnly
open LeanGo.Validate

def zeroOnly (x : UInt32) : UInt32 := x

validate_ir_program prog from "Handwritten/zero.ir.json"

def spec : List SpecEntry := [.mk "Examples.ZeroOnly.zeroOnly" zeroOnly]

theorem zeroOnly_obl :
    Callable.Rel Eq (evalBody (Spec.env spec) prog.«Examples.ZeroOnly.zeroOnly») zeroOnly := by
  validate_obl

theorem prefixed : PreFixed prog (Spec.env spec) := by
  validate_prefixed [zeroOnly_obl]

theorem zeroOnly_explicit (n : Nat) (x : UInt32) (v : Value)
    (h : prog.run n "Examples.ZeroOnly.zeroOnly" [Encode.encode x] = some v) :
    v = Encode.encode (zeroOnly x) :=
  Option.some.inj (((run_rel prefixed (name := "Examples.ZeroOnly.zeroOnly") zeroOnly
    (by validate_lookup) n) x).eq_of_some h).symm

#lean_go_witnesses prog "Examples.ZeroOnly.zeroOnly" zeroOnly zeroOnly_explicit
  namespace Examples.ZeroOnly.W expect failed

/-- The case for input 0 is checked: the program returns there. -/
example : prog.run 64 "Examples.ZeroOnly.zeroOnly" [Encode.encode (0 : UInt32)] =
    some (Encode.encode (zeroOnly 0)) :=
  Examples.ZeroOnly.W.witness_0_0

/-- The case for input 1 is refuted: the program does not return within the fuel. -/
example : (prog.run 64 "Examples.ZeroOnly.zeroOnly" [Encode.encode (1 : UInt32)]).isSome = false :=
  Examples.ZeroOnly.W.nonwitness_0_1

end Examples.ZeroOnly
