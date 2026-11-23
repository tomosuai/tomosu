def add_item(item, items=None):
    items = [] if items is None else items
    items.append(item)
    return items


def total(prices, discounts={}):
    return sum(prices) - discounts.get("total", 0)
