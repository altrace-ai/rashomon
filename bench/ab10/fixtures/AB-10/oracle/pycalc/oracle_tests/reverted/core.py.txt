"""Rounded division, as cmd/calc/calc.go does it."""


def round_div(a, b):
    """a/b to the nearest whole number, a half away from zero."""
    return (a + b // 2) // b
