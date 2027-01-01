# Spark with what it needs to use Delta tables through Unity Catalog.
FROM docker.io/library/maven:3-eclipse-temurin-17@sha256:82f665df438fc87e2e50e7d04c347f3574125fceb384b7864942ecfffd3113d1 AS jars
WORKDIR /src
COPY pom.xml ./
# Spark brings its own Spark, Hadoop, Scala and logging files. javax.annotation-api
# is CDDL or GPL, and nothing needs it to run.
# The site with these files can't always be reached, and sometimes stops answering. So
# this tries a few times, also when nothing has come for a minute. Each try goes on with
# what the one before it got.
RUN for try in 1 2 3 4; do \
      mvn -B -ntp -q dependency:copy-dependencies -DincludeScope=runtime -DoutputDirectory=/jars \
        -DexcludeGroupIds=org.apache.spark,org.scala-lang,org.slf4j,org.apache.logging.log4j \
        -DexcludeArtifactIds=hadoop-client-api,hadoop-client-runtime,hadoop-common,javax.annotation-api & \
      pid=$!; quiet=0; before=; \
      while sleep 2; kill -0 $pid 2>/dev/null; do \
        now=$(du -s /root/.m2 2>/dev/null); quiet=$((quiet + 1)); \
        if [ "$now" != "$before" ]; then quiet=0; before=$now; fi; \
        if [ $quiet -ge 30 ]; then kill -9 $pid; fi; \
      done; \
      wait $pid && exit 0; \
      echo "Try $try failed"; sleep $((try * 15)); \
    done; exit 1
COPY KeyFile.java ./
RUN mkdir classes && javac --release 17 -Xlint:all -Werror -cp "$(echo /jars/unitycatalog-client-*.jar)" -d classes KeyFile.java && \
    jar cf /jars/datawell-keyfile.jar -C classes .

FROM docker.io/library/spark:4.3.0@sha256:69133d4a49a58b1e2738b24788ee885f6b9b6dd2388ff1b613ad1edde6a9b6d5 AS spark

# Where both have a library, only Spark's own version stays.
FROM spark AS extra
COPY --from=jars --chown=spark /jars/ /tmp/extra/
RUN name() { basename "$1" | sed -E 's/-[0-9][0-9.]*.*\.jar$//'; }; \
    for jar in /opt/spark/jars/*.jar; do name "$jar"; done | sort -u > /tmp/names; \
    for jar in /tmp/extra/*.jar; do if grep -qxF "$(name "$jar")" /tmp/names; then rm "$jar"; fi; done; \
    ls /tmp/extra

FROM ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f AS uv

# Spark's Python part needs 3.11 or later, and the image above has 3.10. uv checks the
# download against the checksum that it brings along.
FROM spark AS python
USER root
COPY --from=uv /uv /usr/local/bin/
COPY requirements.txt /tmp/
RUN uv python install --install-dir /opt/python --no-bin 3.13.18 && \
    ln -s /opt/python/cpython-3.13.18-*/bin/python3.13 /opt/python/python3 && \
    uv pip install --python /opt/python/python3 --break-system-packages --no-cache --only-binary :all: \
        --require-hashes --no-deps -r /tmp/requirements.txt
# This module contains Berkeley DB, whose licence can ask whoever passes it on for the
# source of their own program. Python's dbm uses SQLite without it.
RUN rm /opt/python/cpython-3.13.18-*/lib/python3.13/lib-dynload/_dbm.*.so && \
    /opt/python/python3 -c 'import dbm.sqlite3, importlib.util as u, readline; assert readline.backend == "editline"; assert not any(map(u.find_spec, ("_dbm", "_gdbm")))' && \
    { grep -rlaiE 'sleepycat|berkeley db' /opt/python --include='*.so*' --include='python3*'; [ $? = 1 ]; } # 1: none found, 2: an error

FROM spark
COPY --from=extra /tmp/extra/ /opt/spark/jars/
COPY spark-defaults.conf /opt/spark/conf/
COPY --from=python /opt/python /opt/python
# First, so that it is also the one that Spark starts.
ENV PATH=/opt/python:$PATH PYSPARK_PYTHON=/opt/python/python3
ENV SPARK_NO_DAEMONIZE=1
EXPOSE 15002
CMD ["/opt/spark/sbin/start-connect-server.sh"]
