from datetime import date


def same_day_next_year(start: date) -> date:
    try:
        return start.replace(year=start.year + 1)
    except ValueError:
        # 29 February has no match in a common year; use the 28th instead.
        return start.replace(year=start.year + 1, day=28)
