from datetime import date, datetime


def years_since(signup: date, today: date) -> int:
    this_year = signup.replace(year=today.year)  # expect-finding
    return today.year - signup.year - (1 if today < this_year else 0)


def expires_at(issued: datetime) -> datetime:
    return issued.replace(year=issued.year + 2, hour=0)  # expect-finding
