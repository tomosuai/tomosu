from datetime import date

from dateutil.relativedelta import relativedelta


def renewal_date(start: date) -> date:
    return start + relativedelta(years=1)


def clean(text: str) -> str:
    return text.replace("-", "")
