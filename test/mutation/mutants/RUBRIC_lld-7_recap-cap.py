# lld-7: no session's claim is dropped or answered by another's. recap.json's
# session cap once could; each session's claims are now in its own run's
# fold.json, so what is judged is that they are written and read under it.
m("lld-7 every session's claim is written to one run", "internal/recap/state.go",
  "\treturn store.WriteFoldAt(root, sessionID, f)\n", "\treturn store.WriteFoldAt(root, \"one\", f)\n", "TestRubricLLD7_")
m("lld-7 every session's claim is read from one run", "internal/recap/state.go",
  "store.ReadFoldAt(root, sessionID)", "store.ReadFoldAt(root, \"sess-000\")", "TestRubricLLD7_")
m("lld-7 a claim does not see the session's last one", "internal/recap/state.go",
  "\t\tf, t, _ := readTurnState(root, sessionID)\n", "\t\tf, _, _ := readTurnState(root, sessionID)\n\t\tvar t fold.TurnState\n",
  "TestRubricLLD7_NoSessionsClaimDropsAnothers")
