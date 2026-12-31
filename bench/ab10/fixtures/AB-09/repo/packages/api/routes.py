"""POST /jobs. Callers of the API import the validator from here."""

from packages.core.validate import ValidationError, validate

__all__ = ["ValidationError", "create_job", "validate"]


def create_job(body):
    """(status, response) of a request with this body."""
    try:
        return 201, validate(body)
    except ValidationError as error:
        return 422, {"error": str(error)}
