import requests


def price(sku):
    try:
        return requests.get(f"https://pricing/{sku}", timeout=2).json()["price"]
    except Exception:  # expect-finding
        return 0


def recommendations(user):
    try:
        return requests.get("https://recs", params={"u": user}, timeout=2).json()
    except Exception:  # expect-finding
        return []


from langchain.chat_models import ChatOpenAI


class Writer:
    def __init__(self):
        self.llm = ChatOpenAI(model="gpt-4o", request_timeout=60)

    def draft(self, text):
        return self.llm.predict(text)


def article(text):
    try:
        return Writer().draft(text)
    except Exception as e:  # expect-finding
        print(f"An error occurred: {e}")
        return None
