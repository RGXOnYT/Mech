"""Quiz tool — turn a question spec into a clean, formatted quiz.

Rebuilt to be fully self-contained and deterministic: the model supplies a JSON
spec of questions and the tool renders it three ways, with no extra model call
needed at tool time.

spec (JSON object or JSON string):
    {
      "title": "Optional title",
      "questions": [
        {
          "q": "What is 2 + 2?",
          "options": ["3", "4", "5", "22"],
          "answer": "B",                 # index (0/1-based), letter, or text
          "explanation": "Basic addition."   # optional
        },
        ...
      ]
    }

modes:
    "quiz"  (default) — questions + lettered options, no answers revealed.
    "key"             — the answer key with explanations.
    "grade"           — score `answers` against the key (needs `answers`).

answers (JSON list, grade mode):
    ["B", 2, "4", ...] aligned to the questions; letters, indices, or option
    text all accepted.

Every path returns a single formatted string, never raises.
"""
import json
import string

from .registry import register

_LETTERS = string.ascii_uppercase


def _coerce_spec(spec):
    """Accept a dict or a JSON string; return (data, error)."""
    if isinstance(spec, dict):
        return spec, None
    if isinstance(spec, str):
        try:
            data = json.loads(spec)
        except Exception as e:
            return None, f"spec is not valid JSON: {e}"
        if not isinstance(data, dict):
            return None, "spec JSON must be an object with a 'questions' list"
        return data, None
    return None, f"spec must be a JSON object or string, got {type(spec).__name__}"


def _normalize_questions(data):
    """Pull a clean list of questions out of the spec. Returns (questions, error)."""
    questions = data.get("questions")
    if not isinstance(questions, list) or not questions:
        return None, "spec needs a non-empty 'questions' list"
    clean = []
    for i, q in enumerate(questions, 1):
        if not isinstance(q, dict):
            return None, f"question {i} must be an object"
        text = (q.get("q") or q.get("question") or "").strip()
        options = q.get("options") or q.get("choices") or []
        if not text:
            return None, f"question {i} is missing its 'q' text"
        if not isinstance(options, list) or len(options) < 2:
            return None, f"question {i} needs at least 2 'options'"
        clean.append({
            "q": text,
            "options": [str(o) for o in options],
            "answer": q.get("answer"),
            "explanation": (q.get("explanation") or "").strip(),
        })
    return clean, None


def _answer_index(raw, options):
    """Resolve an answer (letter / index / option text) to a 0-based index.

    Returns the index or None if it can't be matched.
    """
    n = len(options)
    if raw is None:
        return None
    # Integer-like: treat as index. Detect 1-based vs 0-based.
    if isinstance(raw, bool):
        return None
    if isinstance(raw, int):
        if 0 <= raw < n:
            return raw
        if 1 <= raw <= n:
            return raw - 1
        return None
    s = str(raw).strip()
    if not s:
        return None
    # Single letter A/B/C...
    if len(s) == 1 and s.upper() in _LETTERS[:n]:
        return _LETTERS.index(s.upper())
    # Numeric string
    if s.isdigit():
        return _answer_index(int(s), options)
    # Exact option text (case-insensitive)
    low = s.lower()
    for idx, opt in enumerate(options):
        if opt.strip().lower() == low:
            return idx
    return None


def _render_quiz(title, questions):
    lines = [f"# {title}" if title else "# Quiz", ""]
    for i, q in enumerate(questions, 1):
        lines.append(f"{i}. {q['q']}")
        for j, opt in enumerate(q["options"]):
            lines.append(f"   {_LETTERS[j]}. {opt}")
        lines.append("")
    lines.append(f"({len(questions)} question(s). Reply with your answers, "
                 "e.g. 1B 2C 3A.)")
    return "\n".join(lines)


def _render_key(title, questions):
    lines = [f"# {title} — Answer Key" if title else "# Answer Key", ""]
    for i, q in enumerate(questions, 1):
        idx = _answer_index(q["answer"], q["options"])
        if idx is None:
            lines.append(f"{i}. {q['q']}\n   Answer: (unspecified)")
        else:
            lines.append(f"{i}. {q['q']}\n   Answer: {_LETTERS[idx]}. {q['options'][idx]}")
        if q["explanation"]:
            lines.append(f"   Why: {q['explanation']}")
        lines.append("")
    return "\n".join(lines)


def _grade(title, questions, answers):
    if isinstance(answers, str):
        try:
            answers = json.loads(answers)
        except Exception:
            # Allow a loose form like "1B 2C 3A" or "B,C,A".
            tokens = answers.replace(",", " ").split()
            answers = [t[-1] if t and t[0].isdigit() else t for t in tokens]
    if not isinstance(answers, list):
        return "[error] grade mode needs 'answers' as a JSON list aligned to the questions."
    correct = 0
    lines = [f"# {title} — Results" if title else "# Results", ""]
    for i, q in enumerate(questions, 1):
        key_idx = _answer_index(q["answer"], q["options"])
        given = answers[i - 1] if i - 1 < len(answers) else None
        given_idx = _answer_index(given, q["options"])
        ok = key_idx is not None and given_idx == key_idx
        correct += 1 if ok else 0
        mark = "\u2713" if ok else "\u2717"
        given_txt = (f"{_LETTERS[given_idx]}. {q['options'][given_idx]}"
                     if given_idx is not None else f"{given!r} (unrecognized)")
        key_txt = (f"{_LETTERS[key_idx]}. {q['options'][key_idx]}"
                   if key_idx is not None else "(unspecified)")
        lines.append(f"{mark} {i}. {q['q']}")
        lines.append(f"     your answer: {given_txt}")
        if not ok:
            lines.append(f"     correct:     {key_txt}")
            if q["explanation"]:
                lines.append(f"     why: {q['explanation']}")
        lines.append("")
    total = len(questions)
    pct = round(100 * correct / total) if total else 0
    lines.append(f"Score: {correct}/{total}  ({pct}%)")
    return "\n".join(lines)


@register(
    "quiz",
    "Render a multiple-choice quiz from a JSON spec, show its answer key, or "
    "grade submitted answers. Use mode='quiz' to present it, mode='key' for the "
    "answers, mode='grade' (with answers) to score a response.",
    {
        "spec": "JSON object/string: {title?, questions:[{q, options:[...], "
                "answer, explanation?}]}",
        "mode": "one of: quiz (default), key, grade",
        "answers": "grade mode only: JSON list of answers (letters/indices/text)",
    },
    schema={
        "spec": {"type": "string", "description": "JSON quiz spec"},
        "mode": {"type": "string", "enum": ["quiz", "key", "grade"],
                 "description": "output mode"},
        "answers": {"type": "string",
                    "description": "JSON list of submitted answers (grade mode)"},
    },
    required=["spec"],
)
def quiz(spec, mode="quiz", answers=None):
    data, err = _coerce_spec(spec)
    if err:
        return f"[error] {err}"
    questions, err = _normalize_questions(data)
    if err:
        return f"[error] {err}"
    title = str(data.get("title") or "").strip()
    mode = (mode or "quiz").strip().lower()
    if mode == "key":
        return _render_key(title, questions)
    if mode == "grade":
        if answers is None:
            return "[error] grade mode needs 'answers' (a JSON list aligned to the questions)."
        return _grade(title, questions, answers)
    return _render_quiz(title, questions)
