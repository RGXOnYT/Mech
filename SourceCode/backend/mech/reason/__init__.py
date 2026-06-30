"""Mech reason — the upgraded agent core.

A drop-in alternative to mech.agent.MechAgent with a smarter loop:

  * plan-then-act    — the model sketches a short plan, then executes it,
                       self-checking after each batch of tool results.
  * parallel tools   — independent native tool_calls run concurrently.
  * resilient calls   — provider/tool errors become recoverable observations
                       with bounded retry + backoff, never a crashed turn.
  * graceful stop     — on hitting the iteration budget the model is given one
                       final no-tools turn to summarise instead of emitting a
                       blunt "(stopped)".
  * path safety       — an optional root-jail (see reason.safety) keeps file
                       and shell tools inside the project tree.

The public surface mirrors MechAgent so server.py can swap it in with a single
line:  from mech.reason import ReasoningAgent as MechAgent
"""
from .core import ReasoningAgent

__all__ = ["ReasoningAgent"]
