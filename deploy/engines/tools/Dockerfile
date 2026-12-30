# Runs the check of the engines. It isn't part of an installation.
FROM docker.io/library/python:3.13-slim@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f
COPY requirements.txt /
RUN pip install --no-cache-dir --require-hashes --only-binary :all: --no-binary pyspark-client -r /requirements.txt
COPY check.py /
USER nobody
CMD ["python", "-u", "/check.py"]
