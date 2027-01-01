package org.datawell;

import io.unitycatalog.client.auth.TokenProvider;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;

/**
 * Takes a session's key for the catalog from a file, each time that it is needed. Otherwise a
 * session keeps the key that it began with, which ends after about an hour. The program for
 * notebooks (internal/runner/notebook.py) writes the file. People's code can read it, as it can
 * read a key in Spark's settings.
 */
public final class KeyFile implements TokenProvider {
  private String file;

  @Override
  public void initialize(Map<String, String> configs) {
    file = configs.get("file");
    if (file == null || file.isEmpty()) {
      throw new IllegalArgumentException("auth.file is missing");
    }
  }

  @Override
  public String accessToken() {
    try {
      return Files.readString(Path.of(file)).strip();
    } catch (IOException e) {
      throw new UncheckedIOException("The key for the catalog is gone", e);
    }
  }

  @Override
  public Map<String, String> configs() {
    return Map.of("type", KeyFile.class.getName(), "file", file);
  }
}
