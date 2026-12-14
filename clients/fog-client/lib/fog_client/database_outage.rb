# frozen_string_literal: true

# FogClient::DatabaseOutage — what an app does while fog's Postgres is away
# for a moment: a restart, a major upgrade, a host reboot. fog notices the
# outage itself, and counts the errors apps report during it against the
# outage instead of filing each one (fog: clients/flare/README.md, "Postgres
# outages"). This is the app's half, for the people and jobs on the other
# end:
#
#   # config/initializers/fog_database_outage.rb
#   require "fog_client/database_outage"
#   FogClient::DatabaseOutage.install(Rails.application)
#
#   class ApplicationJob < ActiveJob::Base
#     retry_on StandardError, wait: :polynomially_longer, attempts: 3
#     include FogClient::DatabaseOutage::Job # after any blanket retry_on
#   end
#
# A request that can't reach the database answers 503 with Retry-After, not
# 500: JSON to a client that asked for JSON, otherwise a short page that
# reloads itself (on a GET) once the database is likely back. The error is
# still reported, as Rails would have reported it, so fog stays the one that
# decides whether it was an outage. A developer (consider_all_requests_local)
# sees Rails' own error page instead.
#
# A job that lost the database while it ran tries again every 15 seconds for
# about five minutes, apart from its other attempts: a restart no longer
# uses up a job's three tries in half a minute. A retried error isn't
# reported; the last one is.
#
# A refusal is not an outage: a pool with no connection to spare
# (ConnectionTimeoutError) is answered and reported as Rails always has.
module FogClient
  module DatabaseOutage
    RETRY_AFTER = 10 # seconds, for the 503
    JOB_WAIT = 15 # seconds between a job's tries
    JOB_ATTEMPTS = 20 # about five minutes of them

    MESSAGE = "The database is unavailable for a moment. Try again shortly."

    class << self
      # Put the middleware just inside Rails' exception handling, where an
      # error from a controller or a view reaches it first.
      def install(app)
        app.config.middleware.insert_after(::ActionDispatch::DebugExceptions, Middleware)
      end

      # Whether error, or one it was raised from (a view wraps what its
      # query raised in ActionView::Template::Error), is the database being
      # out of reach.
      def lost?(error)
        return false unless defined?(::ActiveRecord::ConnectionNotEstablished)

        seen = 0
        while error && seen < 5
          return true if lost_itself?(error)
          error = error.cause
          seen += 1
        end
        false
      end

      # What a job retries on.
      def job_errors = [::ActiveRecord::ConnectionNotEstablished, ::ActiveRecord::ConnectionFailed]

      private

      def lost_itself?(error)
        return true if error.is_a?(::ActiveRecord::ConnectionFailed)
        error.is_a?(::ActiveRecord::ConnectionNotEstablished) &&
          !error.is_a?(::ActiveRecord::ConnectionTimeoutError)
      end
    end

    class Middleware
      def initialize(app)
        @app = app
      end

      def call(env)
        @app.call(env)
      rescue StandardError => e
        raise if env["action_dispatch.show_detailed_exceptions"] || !DatabaseOutage.lost?(e)

        report(e)
        respond(env)
      end

      private

      # What ActionDispatch::Executor would have done with it, had it got
      # that far.
      def report(error)
        return unless defined?(::Rails) && ::Rails.respond_to?(:error)
        ::Rails.error.report(error, handled: false, source: "application.action_dispatch")
      rescue StandardError
        nil
      end

      def respond(env)
        headers = {
          "retry-after" => RETRY_AFTER.to_s,
          "cache-control" => "no-store"
        }
        if json?(env)
          headers["content-type"] = "application/json; charset=utf-8"
          # error for most clients, errors for the apps that answer every
          # failure as a list.
          body = %({"error":"#{MESSAGE}","errors":["#{MESSAGE}"],"status":503})
        else
          headers["content-type"] = "text/html; charset=utf-8"
          body = page(%w[GET HEAD].include?(env["REQUEST_METHOD"]))
        end
        [503, headers, [body]]
      end

      def json?(env)
        [env["HTTP_ACCEPT"], env["CONTENT_TYPE"]].any? { |v| v.to_s.include?("json") } ||
          env["PATH_INFO"].to_s.end_with?(".json")
      end

      # Only a GET reloads itself: reloading a POST's address would ask
      # for a different page.
      def page(reload)
        refresh = reload ? %(<meta http-equiv="refresh" content="#{RETRY_AFTER}">) : ""
        again = reload ? "This page will try again by itself." : "Go back and try again in a moment."
        <<~HTML
          <!DOCTYPE html>
          <html lang="en">
          <head>
          <meta charset="utf-8">
          <meta name="viewport" content="width=device-width, initial-scale=1">
          #{refresh}
          <title>Back in a moment</title>
          <style>
            body { font: 16px/1.5 system-ui, sans-serif; margin: 0; min-height: 100vh;
                   display: grid; place-items: center; color: #222; background: #fafafa; }
            main { max-width: 28rem; padding: 2rem; text-align: center; }
            h1 { font-size: 1.25rem; margin: 0 0 .5rem; }
            p { margin: 0; color: #555; }
            @media (prefers-color-scheme: dark) { body { color: #eee; background: #111; } p { color: #aaa; } }
          </style>
          </head>
          <body><main><h1>Back in a moment</h1><p>The database is restarting. #{again}</p></main></body>
          </html>
        HTML
      end
    end

    # A job that lost the database retries apart from its other attempts.
    # Include it after any blanket retry_on: Active Job tries the handler
    # declared last first.
    module Job
      def self.included(base)
        base.retry_on(*DatabaseOutage.job_errors, wait: JOB_WAIT, attempts: JOB_ATTEMPTS)
      end
    end
  end
end
