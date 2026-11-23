import time

from django.db import IntegrityError, transaction


def reserve(items):
    for attempt in range(3):
        try:
            with transaction.atomic():
                Reservation.objects.create(items=items)
            return
        except IntegrityError:
            time.sleep(0.1)
