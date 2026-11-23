from datetime import date


def renewal_date(start: date) -> date:
    return start.replace(year=start.year + 1)  # expect-finding
