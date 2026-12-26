import Spec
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

def answer (line : String) : String :=
  match line.splitOn "|" with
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
