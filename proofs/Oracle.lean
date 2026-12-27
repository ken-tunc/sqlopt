import Query
import Nulls
/-! The model as a program: reads one case per line and prints the SQL that
the model expects, so that the Go renderer can be compared with it.
Line: `<selected names>|<template>|<pre>|<picks>|<post>`; the template is in
prefix form: `A n`, or `L and|or k` followed by k pairs `mark template`. -/
open Spec

partial def readT : List String → Option (T × List String)
  | "A" :: n :: r => n.toNat?.map (T.atom ·, r)
  | "L" :: op :: k :: r => do
    let op ← if op = "and" then some Op.and else if op = "or" then some Op.or else none
    let rec go : Nat → List String → Option (List (Mark × T) × List String)
      | 0, r => some ([], r)
      | n+1, m :: r => do
        let mark := if m = "-" then none else m.toNat?
        let (x, r) ← readT r
        let (l, r) ← go n r
        return ((mark, x) :: l, r)
      | _, [] => none
    let (l, r) ← go (← k.toNat?) r
    return (.list op l, r)
  | _ => none

def words (s : String) : List String := ((s.splitOn " ").filter (· ≠ ""))

/-- Atom n has the parameter n % 7 when n is odd. -/
def paramOf (n : Nat) : Option Nat := if n % 2 = 1 then some (n % 7) else none

/-! Whole queries. Line: `Q|<names on OR conditions>|<query>|<its SQL>`, the query in prefix form, as
internal/model/queries.go writes it. The tables 0 and 1 are listed. The answer
says whether G7 holds, and G3 to G5 for every name on an OR condition. -/
section
open Whole

def readMark (s : String) : Mark := if s = "-" then none else s.toNat?
def readKind : String → Option Kind
  | "inner" => some .inner | "left" => some .left | "right" => some .right | "full" => some .full | _ => none

mutual
partial def readC : List String → Option (Cond × List String)
  | "b" :: r => some (.base fun _ => .u, r)
  | "o" :: x :: r => do return (.org (← x.toNat?), r)
  | "s" :: x :: y :: r => do return (.same (← x.toNat?) (← y.toNat?), r)
  | "L" :: op :: k :: r => do
    let (l, r) ← readCs (← k.toNat?) r
    return (.list (if op = "and" then .and else .or) l, r)
  | "e" :: r => do let (q, r) ← readQ r; return (.any (fun _ _ => .u) q, r)
  | "f" :: k :: r => do
    let (l, r) ← readCs (← k.toNat?) r
    let (qs, r) ← readQs r
    return (.fn (fun _ _ _ => .u) l qs, r)
  | _ => none
partial def readCs : Nat → List String → Option (Conds × List String)
  | 0, r => some (.nil, r)
  | n+1, m :: r => do let (c, r) ← readC r; let (l, r) ← readCs n r; return (.cons (readMark m) c l, r)
  | _, [] => none
/-- The number of queries, then the queries. -/
partial def readQs : List String → Option (Queries × List String)
  | k :: r => do
    let rec go : Nat → List String → Option (Queries × List String)
      | 0, r => some (.nil, r)
      | n+1, r => do let (q, r) ← readQ r; let (l, r) ← go n r; return (.cons q l, r)
    go (← k.toNat?) r
  | [] => none
partial def readJ : Nat → List String → Option (Joins × List String)
  | 0, r => some (.nil, r)
  | n+1, m :: k :: x :: r => do
    let (rel, r) ← match r with
      | "t" :: t :: r => do pure (Rel.table (← t.toNat?), r)
      | "q" :: r => do let (q, r) ← readQ r; pure (Rel.sub q, r)
      | _ => none
    let (on, r) ← readC r
    let (js, r) ← readJ n r
    return (.cons (readMark m) (← readKind k) (← x.toNat?) rel on js, r)
  | _, _ => none
partial def readQ : List String → Option (Query × List String)
  | "S" :: k :: r => do
    let (js, r) ← readJ (← k.toNat?) r
    let (wh, r) ← readC r
    let (qs, r) ← readQs r
    match r with
    | "e" :: r => return (.select js wh qs (.each (fun _ _ _ => none) fun _ => []), r)
    | "a" :: r => return (.select js wh qs (.all fun _ _ => []), r)
    | _ => none
  | "U" :: op :: r => do
    let op ← match op with | "union" => some SetOp.union | "inter" => some .inter | "except" => some .except | _ => none
    let (a, r) ← readQ r
    let (b, r) ← readQ r
    return (.set op a b, r)
  | _ => none
end

def answerQ (ors tree : String) : String :=
  match readQ (words tree) with
  | some (q, []) => s!"{q.g7 (· < 2) []} {((words ors).filterMap String.toNat?).all fun n => q.top (· == n)}"
  | _ => "bad query"
end

/-! NULLs of outer joins. Line: `N|<claims>|<query>|<its SQL>`, the query in prefix
form, as internal/model/nulls.go writes it. The answer has a 1 for every table
that the analysis flags, else a 0. If there are claims, which come from Go, the
answer repeats them unless they miss a table. -/
namespace Nulls
open Whole

mutual
partial def readQ : List String → Option (Query × List String)
  | "S" :: r => do
    let (src, r) ← readF r
    let (wh, r) ← readC r
    let (cols, r) ← readL r
    match r with
    | "e" :: r => return (.select src wh cols (.each fun l => List.range l.length), r)
    | "s" :: r => return (.select src wh cols .single, r)
    | _ => none
  | "U" :: r => do
    let (a, r) ← readQ r
    let (b, r) ← readQ r
    return (.set (· ++ ·) a b, r)
  | _ => none
partial def readF : List String → Option (From × List String)
  | "1" :: r => some (.one, r)
  | "r" :: x :: r => do
    let (rel, r) ← match r with
      | "t" :: t :: r => do pure (Rel.table (← t.toNat?), r)
      | "q" :: r => do let (q, r) ← readQ r; pure (Rel.sub q, r)
      | "w" :: r => do let (q, r) ← readQ r; pure (Rel.cte q, r)
      | "f" :: r => pure (Rel.fn fun _ => [], r)
      | _ => none
    return (.rel (← x.toNat?) rel, r)
  | "j" :: m :: k :: r => do
    let (a, r) ← readF r
    let (b, r) ← readF r
    let (on, r) ← readC r
    return (.join (readMark m) (← readKind k) a b on, r)
  | _ => none
partial def readC (r : List String) : Option (Cond × List String) := do
  let (qs, r) ← readQs r
  return (.mk (fun _ _ => .u) qs, r)
/-- The number of queries, then the queries. -/
partial def readQs : List String → Option (Queries × List String)
  | k :: r => do
    let rec go : Nat → List String → Option (Queries × List String)
      | 0, r => some (.nil, r)
      | n+1, r => do let (q, r) ← readQ r; let (l, r) ← go n r; return (.cons q l, r)
    go (← k.toNat?) r
  | [] => none
/-- The number of columns, then the columns. -/
partial def readL : List String → Option (Cols × List String)
  | k :: r => do
    let rec go : Nat → List String → Option (Cols × List String)
      | 0, r => some (.nil, r)
      | n+1, "c" :: x :: c :: r => do let (l, r) ← go n r; return (.ref (← x.toNat?) (← c.toNat?) l, r)
      | n+1, "x" :: r => do let (qs, r) ← readQs r; let (l, r) ← go n r; return (.expr (fun _ _ _ => none) qs l, r)
      | _, _ => none
    go (← k.toNat?) r
  | [] => none
end

def answer (claims tree : String) : String :=
  match readQ (words tree) with
  | some (q, []) =>
    let flags := (List.range 5).map fun t => q.may t false
    let claimed := claims.toList.map (· == '1')
    if claimed.length = 5 && (flags.zip claimed).all fun p => !p.1 || p.2 then claims
    else String.ofList (flags.map fun b => if b then '1' else '0')
  | _ => "bad query"
end Nulls

def answer (line : String) : String :=
  match line.splitOn "|" with
  | ["Q", ors, tree, _] => answerQ ors tree
  | ["N", claims, tree, _] => Nulls.answer claims tree
  | [sel, tpl, pre, picks, post] =>
    match readT (words tpl) with
    | some (.list op l, []) =>
      let names := (words sel).filterMap String.toNat?
      let toks := whereText (fun i => names.contains i) op l
      let ps := toks.filterMap fun | .atom a => paramOf a | _ => none
      let (args, idx) := numbers [] ps
      let (out, _) := toks.foldl (fun (acc, idx) t => match t with
        | .atom a => match paramOf a, idx with
          | some _, i :: is => (acc ++ [s!"a{a}", s!"${i+1}"], is)
          | _, is => (acc ++ [s!"a{a}"], is)
        | .and => (acc ++ ["AND"], idx) | .or => (acc ++ ["OR"], idx)
        | .lp => (acc ++ ["("], idx) | .rp => (acc ++ [")"], idx)
        | .tt => (acc ++ ["TRUE"], idx) | .ff => (acc ++ ["FALSE"], idx)) ([], idx)
      let keys := order (words pre) (words picks) (words post)
      " ".intercalate (["WHERE"] ++ out) ++ "|" ++ " ".intercalate keys ++ "|" ++ " ".intercalate (args.map toString)
    | _ => "bad template"
  | _ => "bad line"

partial def loop (i o : IO.FS.Stream) : IO Unit := do
  let line ← i.getLine
  if line.isEmpty then return
  o.putStrLn (answer (line.trimAsciiEnd.toString))
  o.flush
  loop i o

def main : IO Unit := do loop (← IO.getStdin) (← IO.getStdout)
