# frozen_string_literal: true

require "minitest/autorun"
require "json"
begin
  require "active_record"
  require "active_job"
rescue LoadError
  # Run without Rails installed: the tests that need it skip.
end
require_relative "../lib/fog_client/database_outage"

class DatabaseOutageTest < Minitest::Test
  Outage = FogClient::DatabaseOutage

  def setup
    skip "needs activerecord and activejob" unless defined?(ActiveRecord::ConnectionFailed) && defined?(ActiveJob::Base)
  end

  def lost = ActiveRecord::ConnectionNotEstablished.new("connection to server at \"fog-postgres\" failed: Connection refused")

  def call(error, env = {})
    app = ->(_env) { raise error }
    Outage::Middleware.new(app).call({ "REQUEST_METHOD" => "GET", "PATH_INFO" => "/" }.merge(env))
  end

  def test_what_counts_as_the_database_gone
    assert Outage.lost?(lost)
    assert Outage.lost?(ActiveRecord::ConnectionFailed.new("server closed the connection unexpectedly"))
    assert Outage.lost?(ActiveRecord::DatabaseConnectionError.new("could not translate host name"))
    refute Outage.lost?(ActiveRecord::ConnectionTimeoutError.new("could not obtain a connection from the pool"))
    refute Outage.lost?(ActiveRecord::StatementInvalid.new("syntax error"))
    refute Outage.lost?(RuntimeError.new("boom"))
    refute Outage.lost?(nil)
  end

  # A view wraps what its query raised.
  def test_looks_through_a_wrapping_error
    wrapped = begin
      begin
        raise lost
      rescue StandardError
        raise ArgumentError, "while rendering"
      end
    rescue StandardError => e
      e
    end
    assert Outage.lost?(wrapped)
  end

  def test_answers_503_to_a_page_and_reloads_a_get
    status, headers, body = call(lost, "HTTP_ACCEPT" => "text/html")
    assert_equal 503, status
    assert_equal "10", headers["retry-after"]
    assert_equal "no-store", headers["cache-control"]
    assert_match "text/html", headers["content-type"]
    assert_match 'http-equiv="refresh"', body.join
  end

  def test_a_post_is_not_reloaded
    _, _, body = call(lost, "REQUEST_METHOD" => "POST", "HTTP_ACCEPT" => "text/html")
    refute_match "refresh", body.join
    assert_match "Go back", body.join
  end

  def test_answers_json_to_a_client_that_asked_for_it
    status, headers, body = call(lost, "HTTP_ACCEPT" => "application/json")
    assert_equal 503, status
    assert_match "application/json", headers["content-type"]
    parsed = JSON.parse(body.join)
    assert_equal 503, parsed["status"]
    assert_equal [parsed["error"]], parsed["errors"]
  end

  def test_other_errors_go_on_to_rails
    assert_raises(RuntimeError) { call(RuntimeError.new("boom")) }
    assert_raises(ActiveRecord::ConnectionTimeoutError) { call(ActiveRecord::ConnectionTimeoutError.new("pool")) }
  end

  def test_a_developer_sees_rails_own_page
    assert_raises(ActiveRecord::ConnectionNotEstablished) do
      call(lost, "action_dispatch.show_detailed_exceptions" => true)
    end
  end

  def test_the_error_is_still_reported
    reported = []
    reporter = Object.new
    reporter.define_singleton_method(:report) { |e, **opts| reported << [e, opts] }
    rails = Module.new
    rails.define_singleton_method(:error) { reporter }
    Object.const_set(:Rails, rails) unless defined?(::Rails)
    skip "Rails is loaded for real" unless ::Rails.equal?(rails)
    begin
      error = lost
      call(error)
      assert_equal [[error, { handled: false, source: "application.action_dispatch" }]], reported
    ensure
      Object.send(:remove_const, :Rails)
    end
  end

  # The outage retry is declared after the app's blanket one, so it is the
  # one Active Job picks, and it keeps its own count.
  if defined?(ActiveJob::Base)
    class Blanket < ActiveJob::Base
      retry_on StandardError, wait: 0, attempts: 3
      include FogClient::DatabaseOutage::Job
      def perform = nil
    end
  end

  def test_a_job_retries_the_outage_apart_from_its_other_attempts
    handler = Blanket.rescue_handlers.reverse.find { |klass, _| ActiveRecord::ConnectionNotEstablished.ancestors.map(&:name).include?(klass) }
    assert_equal "ActiveRecord::ConnectionNotEstablished", handler&.first

    ActiveJob::Base.queue_adapter = :test
    ActiveJob::Base.logger = Logger.new(nil)
    job = Blanket.new
    # The fifth outage in a row is still retried, though StandardError gave
    # up after three.
    job.exception_executions = { "[StandardError]" => 3, Outage.job_errors.to_s => 4 }
    job.define_singleton_method(:perform) { raise ActiveRecord::ConnectionNotEstablished, "gone" }
    job.perform_now
    assert_equal 1, ActiveJob::Base.queue_adapter.enqueued_jobs.size
    enqueued = ActiveJob::Base.queue_adapter.enqueued_jobs.first
    assert_in_delta Time.now.to_f + Outage::JOB_WAIT, enqueued[:at], 5
  end
end
