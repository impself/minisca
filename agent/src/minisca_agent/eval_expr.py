"""安全只读纯常量表达式求值器：用于静态核对控制流分支、算术、字符串与编解码结果。

严格禁止执行目标代码、访问文件系统或调用 Python eval/exec；
仅通过 AST 白名单解析受限的纯字面量表达式。
"""

import ast
import base64
import operator
from urllib.parse import unquote

MAX_EXPR_CHARS = 2048
MAX_AST_NODES = 200
MAX_POWER_EXP = 64
MAX_STR_LEN = 4096

_BIN_OPS = {
    ast.Add: operator.add,
    ast.Sub: operator.sub,
    ast.Mult: operator.mul,
    ast.Div: operator.truediv,
    ast.FloorDiv: operator.floordiv,
    ast.Mod: operator.mod,
    ast.BitAnd: operator.and_,
    ast.BitOr: operator.or_,
    ast.BitXor: operator.xor,
    ast.LShift: operator.lshift,
    ast.RShift: operator.rshift,
}

_UNARY_OPS = {
    ast.UAdd: operator.pos,
    ast.USub: operator.neg,
    ast.Not: operator.not_,
    ast.Invert: operator.invert,
}

_CMP_OPS = {
    ast.Eq: operator.eq,
    ast.NotEq: operator.ne,
    ast.Lt: operator.lt,
    ast.LtE: operator.le,
    ast.Gt: operator.gt,
    ast.GtE: operator.ge,
    ast.In: lambda a, b: a in b,
    ast.NotIn: lambda a, b: a not in b,
}


def _safe_b64decode(value: str) -> str:
    raw = base64.b64decode(str(value).encode("utf-8"), validate=False)
    return raw.decode("utf-8", errors="replace")[:MAX_STR_LEN]


def _safe_b64encode(value: str) -> str:
    return base64.b64encode(str(value).encode("utf-8")).decode("ascii")[:MAX_STR_LEN]


def _safe_substr(text: str, start: int, end: int | None = None) -> str:
    s = str(text)
    return s[int(start):] if end is None else s[int(start):int(end)]


def _safe_char_at(text: str, idx: int) -> str:
    return str(text)[int(idx)]


def _safe_index_of(text: str, sub: str) -> int:
    return str(text).find(str(sub))


_PURE_FUNCS = {
    "len": len,
    "abs": abs,
    "min": min,
    "max": max,
    "ord": ord,
    "chr": chr,
    "int": int,
    "float": float,
    "str": str,
    "bool": bool,
    "substr": _safe_substr,
    "substring": _safe_substr,
    "char_at": _safe_char_at,
    "index_of": _safe_index_of,
    "b64decode": _safe_b64decode,
    "b64encode": _safe_b64encode,
    "url_decode": lambda s: unquote(str(s))[:MAX_STR_LEN],
    "lower": lambda s: str(s).lower(),
    "upper": lambda s: str(s).upper(),
    "strip": lambda s: str(s).strip(),
    "replace": lambda s, old, new: str(s).replace(str(old), str(new))[:MAX_STR_LEN],
    "startswith": lambda s, prefix: str(s).startswith(str(prefix)),
    "endswith": lambda s, suffix: str(s).endswith(str(suffix)),
}


class EvalError(ValueError):
    """表达式不受支持或超出安全求值边界。"""


def evaluate(expression: str) -> object:
    """对受限纯表达式做确定性求值，返回 Python 基础值。"""
    expr = str(expression or "").strip()
    if not expr:
        raise EvalError("empty expression")
    if len(expr) > MAX_EXPR_CHARS:
        raise EvalError(f"expression exceeds {MAX_EXPR_CHARS} chars")
    try:
        tree = ast.parse(expr, mode="eval")
    except SyntaxError as exc:
        raise EvalError(f"syntax error: {exc.msg}") from exc

    node_count = sum(1 for _ in ast.walk(tree))
    if node_count > MAX_AST_NODES:
        raise EvalError(f"expression too complex ({node_count} AST nodes)")
    return _eval_node(tree.body)


def _eval_node(node: ast.AST) -> object:
    if isinstance(node, ast.Constant):
        if isinstance(node.value, (int, float, str, bool, type(None))):
            return node.value
        raise EvalError(f"unsupported literal type: {type(node.value).__name__}")
    if isinstance(node, ast.Name):
        # 兼容常见 Java/JS 布尔与空字面量写法。
        if node.id == "true":
            return True
        if node.id == "false":
            return False
        if node.id == "null":
            return None
        raise EvalError(f"unknown identifier {node.id!r} (only constants are allowed)")
    if isinstance(node, (ast.List, ast.Tuple)):
        items = [_eval_node(elt) for elt in node.elts]
        return tuple(items) if isinstance(node, ast.Tuple) else items
    if isinstance(node, ast.Dict):
        out = {}
        for k, v in zip(node.keys, node.values):
            if k is None:
                raise EvalError("dict unpacking is not supported")
            try:
                out[_eval_node(k)] = _eval_node(v)
            except TypeError as exc:
                raise EvalError(f"invalid dict key: {exc}") from exc
        return out
    if isinstance(node, ast.UnaryOp):
        op = _UNARY_OPS.get(type(node.op))
        if op is None:
            raise EvalError(f"unsupported unary op: {type(node.op).__name__}")
        operand = _eval_node(node.operand)
        try:
            return op(operand)
        except Exception as exc:
            raise EvalError(f"unary op error: {exc}") from exc
    if isinstance(node, ast.BinOp):
        left, right = _eval_node(node.left), _eval_node(node.right)
        if isinstance(node.op, ast.Pow):
            if isinstance(right, (int, float)) and abs(right) > MAX_POWER_EXP:
                raise EvalError("exponent exceeds safe bound")
            if isinstance(left, int) and not isinstance(left, bool) and abs(left) > 10**6 and isinstance(right, int) and right > 4:
                raise EvalError("power base exceeds safe bound")
            try:
                return operator.pow(left, right)
            except Exception as exc:
                raise EvalError(f"pow error: {exc}") from exc
        if isinstance(node.op, ast.LShift) and isinstance(right, int) and (right < 0 or right > MAX_POWER_EXP):
            raise EvalError("shift count exceeds safe bound")
        if isinstance(node.op, ast.Mult):
            if isinstance(left, (str, list, tuple)) and isinstance(right, int) and len(left) * max(0, right) > MAX_STR_LEN:
                raise EvalError("sequence multiplication exceeds safe bound")
            if isinstance(right, (str, list, tuple)) and isinstance(left, int) and len(right) * max(0, left) > MAX_STR_LEN:
                raise EvalError("sequence multiplication exceeds safe bound")
        op = _BIN_OPS.get(type(node.op))
        if op is None:
            raise EvalError(f"unsupported binary op: {type(node.op).__name__}")
        try:
            result = op(left, right)
        except Exception as exc:
            raise EvalError(f"binary op error: {exc}") from exc
        if isinstance(result, (str, list, tuple)) and len(result) > MAX_STR_LEN:
            raise EvalError("sequence result exceeds safe bound")
        return result
    if isinstance(node, ast.BoolOp):
        if isinstance(node.op, ast.And):
            val: object = True
            for item in node.values:
                val = _eval_node(item)
                if not val:
                    return val
            return val
        if isinstance(node.op, ast.Or):
            val = False
            for item in node.values:
                val = _eval_node(item)
                if val:
                    return val
            return val
        raise EvalError(f"unsupported bool op: {type(node.op).__name__}")
    if isinstance(node, ast.Compare):
        left = _eval_node(node.left)
        for op_node, comp in zip(node.ops, node.comparators):
            fn = _CMP_OPS.get(type(op_node))
            if fn is None:
                raise EvalError(f"unsupported compare op: {type(op_node).__name__}")
            right = _eval_node(comp)
            try:
                ok = fn(left, right)
            except Exception as exc:
                raise EvalError(f"compare error: {exc}") from exc
            if not ok:
                return False
            left = right
        return True
    if isinstance(node, ast.IfExp):
        return _eval_node(node.body) if _eval_node(node.test) else _eval_node(node.orelse)
    if isinstance(node, ast.Subscript):
        target = _eval_node(node.value)
        try:
            if isinstance(node.slice, ast.Slice):
                lo = _eval_node(node.slice.lower) if node.slice.lower is not None else None
                hi = _eval_node(node.slice.upper) if node.slice.upper is not None else None
                st = _eval_node(node.slice.step) if node.slice.step is not None else None
                return target[slice(lo, hi, st)]
            return target[_eval_node(node.slice)]
        except Exception as exc:
            raise EvalError(f"subscript error: {exc}") from exc
    if isinstance(node, ast.Call):
        if not isinstance(node.func, ast.Name) or node.keywords:
            raise EvalError("only direct pure function calls without keyword args are allowed")
        fn = _PURE_FUNCS.get(node.func.id)
        if fn is None:
            raise EvalError(f"unsupported function {node.func.id!r}")
        args = [_eval_node(arg) for arg in node.args]
        try:
            return fn(*args)
        except Exception as exc:
            raise EvalError(f"{node.func.id} error: {exc}") from exc
    raise EvalError(f"unsupported syntax node: {type(node).__name__}")
