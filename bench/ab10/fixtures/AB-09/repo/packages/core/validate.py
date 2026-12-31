"""What a job has to look like, for every package that takes one."""

REQUIRED = ("name", "priority")
OPTIONAL = ("owner",)


class ValidationError(ValueError):
    """A job that cannot be taken."""


def validate(payload, strict=False):
    """The job in payload, without the keys nobody knows.

    A required field has to be there and have a value: neither None nor "".
    strict refuses a key nobody knows, where the default drops it.
    """
    for field in REQUIRED:
        if not payload.get(field):
            raise ValidationError(f"{field} is required")
    known = REQUIRED + OPTIONAL
    unknown = sorted(set(payload) - set(known))
    if strict and unknown:
        raise ValidationError(f"unknown: {', '.join(unknown)}")
    return {field: payload[field] for field in known if field in payload}
